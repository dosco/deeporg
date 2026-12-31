package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

const (
	mongoEventHead  = "_graphjin_change_head"
	mongoEventTable = "_graphjin_change_events"
)

func (db *dbContext) checkMongoJournalStorage(ctx context.Context, collections ...string) error {
	conn, err := db.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return databaseRaw(ctx, conn, func(raw any) error {
		check, ok := raw.(interface {
			CheckMutationJournalStorage(context.Context, string) error
		})
		if !ok {
			return errors.New("MongoDB driver does not support durable mutation storage")
		}
		for _, name := range collections {
			if err := check.CheckMutationJournalStorage(ctx, name); err != nil {
				return err
			}
		}
		return nil
	})
}

func mongoChangePosition(ctx context.Context, conn matchConnection) (int64, error) {
	const lookup = `{"operation":"findOne","collection":"` + mongoEventHead + `","filter":{"_id":"changes"}}`
	var body []byte
	if err := databaseQueryRow(ctx, conn, lookup).Scan(&body); err != nil {
		return 0, err
	}
	var record struct{ Seq *int64 }
	if err := json.Unmarshal(body, &record); err != nil {
		return 0, err
	}
	if record.Seq == nil || *record.Seq < 0 {
		return 0, fmt.Errorf("%w: provision the MongoDB event counter", ErrMutationEventsUnavailable)
	}
	return *record.Seq, nil
}

func recordMongoChange(ctx context.Context, tx *sql.Tx, event MutationEvent) error {
	const advance = `{"operation":"updateOne","collection":"` + mongoEventHead + `","filter":{"_id":"changes"},"update":{"$inc":{"seq":1}}}`
	out, err := databaseExec(ctx, tx, advance)
	if err != nil {
		return err
	}
	if n, err := out.RowsAffected(); err != nil || n != 1 {
		return errors.Join(ErrMutationEventsUnavailable, err)
	}
	event.Position, err = mongoChangePosition(ctx, tx)
	if err != nil {
		return err
	}
	body, err := json.Marshal(event)
	if err != nil {
		return err
	}
	const appendEvent = `{"operation":"insertOne","collection":"` + mongoEventTable + `","document":{"_id":"$1","source":"$2","body":"$3"}}`
	_, err = databaseExec(ctx, tx, appendEvent, event.Position, event.Source, string(body))
	return err
}

func (db *dbContext) readMongoMutationEvents(ctx context.Context, after int64) ([]MutationEvent, error) {
	const query = `{"operation":"mutationEventPage","collection":"` + mongoEventTable + `","field_name":"events","pipeline":[{"$match":{"source":"$1","_id":{"$gt":"$2"}}},{"$sort":{"_id":1}},{"$limit":100}]}`
	var body []byte
	if err := databaseQueryRow(ctx, db.db, query, db.name, after).Scan(&body); err != nil {
		return nil, err
	}
	var page struct {
		Events []struct {
			ID   int64
			Body string
		}
	}
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, err
	}
	var out []MutationEvent
	for _, record := range page.Events {
		var event MutationEvent
		if err := json.Unmarshal([]byte(record.Body), &event); err != nil {
			return nil, fmt.Errorf("invalid event at position %d: %w", record.ID, err)
		}
		event.Position, event.Source = record.ID, db.name
		out = append(out, event)
	}
	return out, nil
}
