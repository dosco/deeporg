package psql_test

import (
	"sync"
	"testing"

	"github.com/dosco/graphjin/core/v3/internal/qcode"
)

// One compiler serves every request, so statements it compiles at the same
// time must not share the dialect's render state. MongoDB numbers each
// related-table lookup it renders; a shared counter or lookup map would hand
// one statement another's names, and -race reports the shared writes.
func TestMongoDBConcurrentCompilesKeepRenderStateApart(t *testing.T) {
	qcc, pc := newDialectCompilers(t, "mongodb")
	queries := []string{
		`{ users(where: { products: { price: { gte: 10 }, id: { gt: 1 } } }) { id } }`,
		`{ users(where: { or: [{ products: { price: { gte: 10 }, id: { gt: 1 } } }, { products: { price: { lt: 5 }, id: { lt: 3 } } }] }) { id } }`,
		`{ products(where: { price: { gte: 10, lte: 20 } }) { id } }`,
	}
	reqs := make([]*qcode.QCode, len(queries))
	want := make([]string, len(queries))
	for i, q := range queries {
		qc, err := qcc.Compile([]byte(q), nil, "user", "")
		if err != nil {
			t.Fatal(err)
		}
		reqs[i] = qc
		_, out, err := pc.CompileEx(qc)
		if err != nil {
			t.Fatal(err)
		}
		want[i] = string(out)
	}

	var wg sync.WaitGroup
	errs := make(chan string, 64)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for n := 0; n < 25; n++ {
				i := (g + n) % len(reqs)
				_, out, err := pc.CompileEx(reqs[i])
				if err != nil {
					errs <- err.Error()
					return
				}
				if string(out) != want[i] {
					errs <- "query " + queries[i] + " compiled differently under concurrency:\n" + string(out) + "\nwant:\n" + want[i]
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
}
