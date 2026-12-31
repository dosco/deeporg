package mongodriver

import (
	"context"
	"errors"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// CheckMutationJournalStorage verifies a transaction-capable topology and a
// private collection where the _id index enforces uniqueness globally.
func (c *Conn) CheckMutationJournalStorage(ctx context.Context, name string) error {
	var hello struct {
		SetName string `bson:"setName"`
		Msg     string `bson:"msg"`
	}
	if err := c.db.RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Decode(&hello); err != nil {
		return err
	}
	if hello.SetName == "" && hello.Msg != "isdbgrid" {
		return errors.New("journal storage requires a replica set or sharded cluster")
	}
	specs, err := c.db.ListCollectionSpecifications(ctx, bson.M{"name": name, "type": "collection"})
	if err != nil {
		return err
	}
	if len(specs) != 1 || specs[0].IDIndex.Name != "_id_" || specs[0].ReadOnly {
		return errors.New("provision an ordinary writable private journal collection with its _id index")
	}
	if hello.Msg == "isdbgrid" {
		var stats struct {
			Sharded *bool `bson:"sharded"`
		}
		if err := c.db.RunCommand(ctx, bson.D{{Key: "collStats", Value: name}}).Decode(&stats); err != nil {
			return err
		}
		if stats.Sharded == nil || *stats.Sharded {
			return errors.New("private journal collections must remain unsharded")
		}
	}
	return nil
}
