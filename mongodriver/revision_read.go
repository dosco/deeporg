package mongodriver

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readconcern"
)

type documentHistoryEntry struct {
	ID       string    `bson:"_id" json:"-"`
	Scope    *string   `bson:"scope" json:"scope,omitempty"`
	Shape    string    `bson:"shape" json:"shape"`
	Previous string    `bson:"previous" json:"previous"`
	Before   bson.M    `bson:"before" json:"before"`
	After    bson.M    `bson:"after" json:"after"`
	At       time.Time `bson:"at" json:"at"`
}

// ReadDocumentRevision resolves the authorized point selection and the private
// history under one snapshot. Standalone history is part of the selected BSON
// document. Replica and sharded sources use a snapshot transaction.
func (c *Conn) ReadDocumentRevision(ctx context.Context, query string, args []any, shape, scope, revision string) ([]byte, error) {
	return c.readDocumentHistory(ctx, query, args, shape, scope, revision, time.Time{})
}

// ReadDocumentRevisionAt reads candidate snapshots for the authorized row.
func (c *Conn) ReadDocumentRevisionAt(ctx context.Context, query string, args []any, shape, scope string, at time.Time) ([]byte, error) {
	return c.readDocumentHistory(ctx, query, args, shape, scope, "", at)
}

func (c *Conn) readDocumentHistory(ctx context.Context, query string, args []any, shape, scope, revision string, at time.Time) ([]byte, error) {
	read, err := boundDocumentPlan(query, args)
	if err != nil {
		return nil, err
	}
	if read.Operation != OpAggregate || read.Collection == "" {
		return nil, errors.New("mongodriver: revision history requires an authorized document selection")
	}
	standalone, err := c.StandaloneRevisions(ctx)
	if err != nil {
		return nil, err
	}
	if !standalone {
		session, err := c.client.StartSession()
		if err != nil {
			return nil, err
		}
		defer session.EndSession(context.WithoutCancel(ctx))
		if err := session.StartTransaction(options.Transaction().SetReadConcern(readconcern.Snapshot())); err != nil {
			return nil, err
		}
		ctx = mongo.NewSessionContext(ctx, session)
		defer session.AbortTransaction(context.WithoutCancel(ctx))
	}
	pipeline := make(bson.A, len(read.Pipeline))
	for i, stage := range read.Pipeline {
		pipeline[i] = convertSortOrderedToSort(translateFieldsInMap(stage))
	}
	cursor, err := c.db.Collection(read.Collection).Aggregate(ctx, pipeline)
	if err != nil {
		return nil, err
	}
	var selected []struct {
		ID      any                    `bson:"_id"`
		History []documentHistoryEntry `bson:"_gj_revision_history"`
	}
	if err := cursor.All(ctx, &selected); err != nil {
		return nil, err
	}
	if len(selected) != 1 || selected[0].ID == nil {
		return nil, nil
	}
	entries := selected[0].History
	if !standalone {
		var account any
		if scope != "" {
			account = scope
		}
		filter := bson.M{"row_id": selected[0].ID, "shape": shape, "scope": account}
		if revision == "" {
			filter["at"] = bson.M{"$lte": at}
		} else {
			filter["$or"] = bson.A{bson.M{"_id": revision}, bson.M{"previous": revision}}
		}
		history := c.db.Collection("_gj_revision_" + read.Collection)
		// Use binary comparisons for tokens and the captured BSON identity.
		cursor, err := history.Find(ctx, filter, options.Find().SetCollation(&options.Collation{Locale: "simple"}))
		if err != nil {
			return nil, err
		}
		if err := cursor.All(ctx, &entries); err != nil {
			return nil, err
		}
	}
	result := make(map[string]documentHistoryEntry)
	for _, entry := range entries {
		if entry.Shape != shape || (scope == "" && entry.Scope != nil) ||
			(scope != "" && (entry.Scope == nil || *entry.Scope != scope)) ||
			(revision != "" && entry.ID != revision && entry.Previous != revision) ||
			(revision == "" && (entry.At.IsZero() || entry.At.After(at))) {
			continue
		}
		if _, duplicate := result[entry.ID]; duplicate {
			return nil, errors.New("mongodriver: ambiguous history revision")
		}
		result[entry.ID] = entry
	}
	return json.Marshal(result)
}
