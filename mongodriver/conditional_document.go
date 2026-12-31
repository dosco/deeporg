package mongodriver

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func boundDocumentPlan(query string, args []any) (*QueryDSL, error) {
	plan, err := ParseQuery(query)
	if err == nil {
		err = plan.SubstituteParams(args)
	}
	return plan, err
}

func (c *Conn) DocumentMatchImageSupported(ctx context.Context) (bool, error) {
	var hello struct {
		MaxWireVersion int `bson:"maxWireVersion"`
	}
	err := c.db.RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Decode(&hello)
	return hello.MaxWireVersion >= 17, err // MongoDB 6.0 introduced $documents.
}

// ApplyDocumentMatch applies a guarded write and captures its document image
// in a single server operation. The ordinary authorized response projection
// runs on that image, including for a document that has just been deleted.
func (c *Conn) ApplyDocumentMatch(ctx context.Context, writeSQL string, writeArgs []any, readSQL string, readArgs []any, before bool) ([]byte, bool, error) {
	write, err := boundDocumentPlan(writeSQL, writeArgs)
	if err != nil {
		return nil, false, err
	}
	read, err := boundDocumentPlan(readSQL, readArgs)
	if err != nil {
		return nil, false, err
	}
	hidden := read.Operation == OpNull
	if write.Collection == "" || len(write.Filter) == 0 || !hidden && (read.Operation != OpAggregate || read.Collection != write.Collection) {
		return nil, false, errors.New("mongodriver: invalid conditional document plan")
	}
	collation, err := c.documentCollation(ctx, write.Collection)
	if err != nil {
		return nil, false, err
	}
	coll := c.db.Collection(write.Collection)
	filter := translateFieldsInMap(write.Filter)
	var result *mongo.SingleResult
	switch write.Operation {
	case OpUpdateOne:
		image := options.After
		if before {
			image = options.Before
		}
		result = coll.FindOneAndUpdate(ctx, filter, translateFieldsInMap(write.Update), options.FindOneAndUpdate().SetReturnDocument(image))
	case OpDeleteOne:
		result = coll.FindOneAndDelete(ctx, filter)
	default:
		return nil, false, errors.New("mongodriver: conditional image needs an update or delete")
	}
	var doc bson.Raw
	if err := result.Decode(&doc); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if hidden {
		body, err := json.Marshal(map[string]any{read.FieldName: nil})
		return body, true, err
	}
	// Embed the native BSON document as a literal. Applying the projection
	// as an aggregation preserves read policy and the collection collation.
	pipeline := bson.A{bson.M{"$documents": bson.M{"$literal": bson.A{doc}}}}
	for _, stage := range read.Pipeline {
		pipeline = append(pipeline, convertSortOrderedToSort(translateFieldsInMap(stage)))
	}
	cursor, err := c.db.Aggregate(ctx, pipeline, options.Aggregate().SetCollation(collation))
	if err != nil {
		return nil, true, fmt.Errorf("mongodriver: project conditional write: %w", err)
	}
	var docs []bson.M
	if err := cursor.All(ctx, &docs); err != nil {
		return nil, true, err
	}
	rows, err := marshalAggregate(read, docs)
	if err != nil {
		return nil, true, err
	}
	defer rows.Close()
	value := make([]driver.Value, 1)
	if err := rows.Next(value); err != nil {
		return nil, true, err
	}
	body, ok := value[0].([]byte)
	if !ok {
		return nil, true, errors.New("mongodriver: conditional image is not JSON")
	}
	return body, true, nil
}

func (c *Conn) documentCollation(ctx context.Context, name string) (*options.Collation, error) {
	collections, err := c.db.ListCollectionSpecifications(ctx, bson.M{"name": name, "type": "collection"})
	if err != nil {
		return nil, err
	}
	if len(collections) != 1 || collections[0].IDIndex.Name != "_id_" {
		return nil, errors.New("mongodriver: the conditional write needs a collection with an _id index")
	}
	collation := &options.Collation{Locale: "simple"}
	if raw, ok := collections[0].Options.Lookup("collation").DocumentOK(); ok {
		if err := bson.Unmarshal(raw, collation); err != nil {
			return nil, err
		}
	}
	return collation, nil
}
