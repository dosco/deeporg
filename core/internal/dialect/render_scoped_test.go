package dialect

import (
	"fmt"
	"testing"

	"github.com/dosco/graphjin/core/v3/internal/qcode"
)

// ForRender must return the outer dialect type with empty render state. A type
// that embeds MongoDBDialect without its own ForRender would get the promoted
// one and silently compile as MongoDB.
func TestForRenderKeepsDialectTypeAndClearsState(t *testing.T) {
	for _, d := range []RenderScoped{
		&MongoDBDialect{EnableCamelcase: true},
		&CassandraDialect{MongoDBDialect{EnableCamelcase: true}},
		&ClickHouseDialect{MongoDBDialect{EnableCamelcase: true}},
	} {
		got := d.ForRender()
		if fmt.Sprintf("%T", got) != fmt.Sprintf("%T", d) {
			t.Errorf("%T.ForRender() returned %T", d, got)
			continue
		}
		if got == Dialect(d.(Dialect)) {
			t.Errorf("%T.ForRender() returned the shared dialect", d)
		}
	}

	m := &MongoDBDialect{EnableCamelcase: true}
	m.pipelineDepth = 2
	m.relatedSeq = 3
	m.relatedFilters = map[*qcode.Exp]string{{}: "__gj_related_3"}
	c := m.ForRender().(*MongoDBDialect)
	if !c.EnableCamelcase {
		t.Error("ForRender dropped the dialect's configuration")
	}
	if c.pipelineDepth != 0 || c.relatedSeq != 0 || c.relatedFilters != nil {
		t.Errorf("ForRender kept render state: %+v", c.mongoRenderState)
	}
}
