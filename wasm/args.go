//go:build wasm && js

package main

import (
	"encoding/json"
	"errors"
	"syscall/js"
)

type queryArgs struct {
	userID, accountID int64
	query             string
	vars              json.RawMessage
}

func processArgs(qa *queryArgs, args []js.Value, argName string) (err js.Value) {
	if len(args) < 1 {
		err = toJSError(errors.New("required argument: " + argName))
		return
	}
	query := args[0]

	if query.Type() != js.TypeString || query.String() == "" {
		err = toJSError(errors.New("argument missing: " + argName))
		return
	}
	qa.query = query.String()

	return processCommonArgs(qa, args[1:])
}

func processCommonArgs(qa *queryArgs, args []js.Value) (err js.Value) {
	if len(args) < 2 || args[1].Type() != js.TypeObject {
		return toJSError(errors.New("expected variables and options with userID and accountID"))
	}
	vars := args[0]

	if vars.Type() != js.TypeObject &&
		vars.Type() != js.TypeNull &&
		vars.Type() != js.TypeUndefined {
		err = toJSError(
			errors.New("variables argument can only be an object or null"))
		return
	}

	if vars.Type() == js.TypeObject {
		val := js.Global().Get("JSON").Call("stringify", vars)
		qa.vars = json.RawMessage(val.String())
	}

	opts := args[1]
	user, account := opts.Get("userID"), opts.Get("accountID")
	isInteger := js.Global().Get("Number").Get("isSafeInteger")
	if !isInteger.Invoke(user).Bool() || !isInteger.Invoke(account).Bool() || user.Float() < 1 || account.Float() < 1 {
		return toJSError(errors.New("userID and accountID must be positive safe integers"))
	}
	qa.userID, qa.accountID = int64(user.Float()), int64(account.Float())
	return
}
