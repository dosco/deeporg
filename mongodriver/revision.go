package mongodriver

import (
	"context"
	"database/sql/driver"
	"errors"
	"maps"
	"regexp"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const embeddedHistory = "_gj_revision_history"

// BSON snapshots retain
// native types and distinguish a missing field from a field containing null.
func (c *Conn) revisionUpdate(ctx context.Context, q *QueryDSL) (driver.Result, error) {
	opt := q.Options
	col, ok := opt["column"].(string)
	if !ok || col == "" {
		return nil, errors.New("missing revision column")
	}
	seen, ok := opt["seen"].(string)
	if !ok {
		return nil, errors.New("missing revision token")
	}
	next := opt["next"]
	fields, _ := opt["fields"].([]any)
	coll := c.db.Collection(q.Collection)
	history := c.db.Collection("_gj_revision_" + q.Collection)
	// Retain the collection collation for the key and the role predicate.
	// A literal, anchored regex also checks the opaque token byte-for-byte.
	filter := bson.M{"$and": bson.A{translateFieldsInMap(q.Filter), bson.M{col: bson.M{"$eq": seen, "$regex": `\A` + regexp.QuoteMeta(seen) + `\z`}}}}
	proj := bson.M{"_id": 1}
	for _, f := range fields {
		name, ok := f.(string)
		if !ok {
			return nil, errors.New("invalid history field")
		}
		proj[name] = 1
	}
	var before bson.M
	err := coll.FindOne(ctx, filter, options.FindOne().SetProjection(proj)).Decode(&before)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return driver.RowsAffected(0), nil
	}
	if err != nil {
		return nil, err
	}
	set, ok := q.Update["$set"].(map[string]any)
	if !ok {
		return nil, errors.New("missing revision assignments")
	}
	// Values bound from a JSON patch arrive as text. Decode into BSON
	// once, preserving integer precision in nested objects and arrays.
	jsonFields, _ := opt["json_fields"].([]any)
	for _, f := range jsonFields {
		name, ok := f.(string)
		if !ok {
			return nil, errors.New("invalid revision patch field")
		}
		body, ok := set[name].(string)
		if !ok {
			return nil, errors.New("invalid revision JSON value")
		}
		var decoded bson.M
		if err := bson.UnmarshalExtJSON([]byte(`{"v":`+body+`}`), false, &decoded); err != nil {
			return nil, err
		}
		set[name] = decoded["v"]
	}
	update := bson.M{"$set": set}
	var undo any
	if opt["undo"] == true {
		undo = seen
		type priorEntry struct {
			Before bson.M  `bson:"before"`
			Scope  *string `bson:"scope"`
		}
		var prior priorEntry
		match := bson.M{"_id": seen, "row_id": before["_id"], "shape": opt["shape"], "scope": opt["scope"]}
		if c.session != nil {
			err = history.FindOne(ctx, match).Decode(&prior)
		} else {
			var doc struct {
				Entries []priorEntry `bson:"_gj_revision_history"`
			}
			err = coll.FindOne(ctx, filter, options.FindOne().SetProjection(bson.M{embeddedHistory: bson.M{"$elemMatch": match}})).Decode(&doc)
			if err == nil {
				if len(doc.Entries) != 1 {
					return driver.RowsAffected(0), nil
				}
				prior = doc.Entries[0]
			}
		}
		if errors.Is(err, mongo.ErrNoDocuments) {
			return driver.RowsAffected(0), nil
		}
		if err != nil {
			return nil, err
		}
		// A collection may match account strings under a case-insensitive
		// collation. Authorize restoration with the exact recorded identifier.
		if prior.Scope == nil && opt["scope"] != nil || prior.Scope != nil && *prior.Scope != opt["scope"] {
			return driver.RowsAffected(0), nil
		}
		unset := bson.M{}
		for _, f := range fields {
			name := f.(string)
			if val, present := prior.Before[name]; present {
				set[name] = val
			} else {
				delete(set, name)
				unset[name] = ""
			}
		}
		if len(unset) > 0 {
			update["$unset"] = unset
		}
	}
	set[col] = next
	entry := bson.M{"_id": next, "row_id": before["_id"], "previous": seen, "undo": undo, "actor": opt["actor"], "shape": opt["shape"], "scope": opt["scope"], "role": opt["role"], "at": time.Now().UTC(), "before": before}
	if c.session == nil {
		// A single-document write applies scalar replacements, removals, and
		// the receipt together. The revision predicate protects the pre-image
		// read above. A document validator or size error rejects the whole edit.
		if len(fields) > 0 {
			after := maps.Clone(before)
			unset, _ := update["$unset"].(bson.M)
			for _, field := range fields {
				name := field.(string)
				if v, ok := set[name]; ok {
					after[name] = v
				}
				if _, removed := unset[name]; removed {
					delete(after, name)
				}
			}
			entry["after"] = after
			update["$push"] = bson.M{embeddedHistory: entry}
		}
		result, err := coll.UpdateOne(ctx, filter, update)
		if err != nil {
			return nil, err
		}
		return driver.RowsAffected(result.MatchedCount), nil
	}
	var after bson.M
	err = coll.FindOneAndUpdate(ctx, filter, update, options.FindOneAndUpdate().SetReturnDocument(options.After).SetProjection(proj)).Decode(&after)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return driver.RowsAffected(0), nil
	}
	if err != nil {
		return nil, err
	}
	if len(fields) > 0 {
		entry["after"] = after
		_, err = history.InsertOne(ctx, entry)
		if err != nil {
			return nil, err
		}
	}
	return driver.RowsAffected(1), nil
}

func (c *Conn) StandaloneRevisions(ctx context.Context) (bool, error) {
	var hello struct {
		SetName string `bson:"setName"`
		Msg     string `bson:"msg"`
	}
	if err := c.db.RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Decode(&hello); err != nil {
		return false, err
	}
	return hello.SetName == "" && hello.Msg != "isdbgrid", nil
}
