//go:build wasm && js

package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"syscall/js"

	"github.com/dosco/graphjin/core/v4"
	"strings"
)

func main() {
	js.Global().Set("createGraphJin", graphjinFunc())
	<-make(chan bool)
}

func graphjinFunc() js.Func {
	fn := js.FuncOf(func(this js.Value, args []js.Value) interface{} {
		if len(args) != 2 || args[0].Type() != js.TypeString || args[1].Type() != js.TypeObject {
			return toJSError(errors.New("expected a sources configuration and a database"))
		}
		var conf core.Config
		decoder := json.NewDecoder(strings.NewReader(args[0].String()))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&conf); err != nil {
			return toJSError(err)
		}
		if err := conf.NormalizeSources(); err != nil {
			return toJSError(err)
		}
		if len(conf.Resolved.Databases) != 1 {
			return toJSError(errors.New("expected exactly one database source"))
		}
		dbv := args[1]
		var db *sql.DB
		switch conf.Resolved.DBType {
		case "mysql":
			db = sql.OpenDB(NewMyDBConn(dbv))
		case "postgres":
			db = sql.OpenDB(NewPgDBConn(dbv))
		default:
			return toJSError(errors.New("expected a postgres or mysql database source"))
		}

		h := js.FuncOf(func(this js.Value, args []js.Value) interface{} {
			resolve := args[0]
			reject := args[1]

			go func() {
				gj, err := core.NewGraphJin(&conf, db)
				if err != nil {
					reject.Invoke(toJSError(err))
				} else {
					resolve.Invoke(newGraphJinObj(gj))
				}
			}()
			return nil
		})
		return js.Global().Get("Promise").New(h)
	})
	return fn
}

func newGraphJinObj(gj *core.GraphJin) map[string]interface{} {
	return map[string]interface{}{
		"query":     query(gj),
		"subscribe": subscribe(gj),
	}
}
