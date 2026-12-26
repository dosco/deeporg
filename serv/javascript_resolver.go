package serv

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/dop251/goja"
	"github.com/dosco/graphjin/core/v4"
)

// JavaScript resolvers supply external fields. Only the operator can install
// scripts, in a separate directory from editable workflows. Share compiled
// code, never the runtime or the caller's headers and credentials.
type javascriptResolver struct {
	program *goja.Program
}

func javascriptResolverFactory(fs assetStore) core.ResolverFn {
	return func(props core.ResolverProps) (core.Resolver, error) {
		name, _ := props["script"].(string)
		if !strings.HasSuffix(name, ".js") || strings.ContainsAny(name, `/\:`) {
			return nil, fmt.Errorf("javascript resolver requires a .js filename under resolvers/")
		}
		if fs == nil {
			return nil, fmt.Errorf("javascript resolver requires a configuration filesystem")
		}
		path := filepath.Join("resolvers", name)
		src, err := fs.Get(path)
		if err != nil {
			return nil, fmt.Errorf("read resolver %s: %w", path, err)
		}
		// Keep serialization inside the interruptible runtime. This also
		// handles circular objects without walking arbitrary JS values in Go.
		program, err := goja.Compile(path, string(src)+`
			;(() => {
				const result = resolve({id: __recordID});
				if (result instanceof Promise) {
					throw new TypeError("resolve must return a synchronous JSON value");
				}
				return JSON.stringify(result);
			})();
		`, true)
		if err != nil {
			return nil, fmt.Errorf("compile resolver %s: %w", path, err)
		}
		return &javascriptResolver{program: program}, nil
	}
}

func (r *javascriptResolver) Resolve(ctx context.Context, req core.ResolverReq) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	vm := goja.New()
	vm.SetMaxCallStackSize(512)
	if err := vm.Set("__recordID", req.ID); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { vm.Interrupt(ctx.Err()) })
	defer stop()
	value, err := vm.RunProgram(r.program)
	if err != nil {
		return nil, fmt.Errorf("javascript resolver: %w", err)
	}
	if goja.IsUndefined(value) {
		return nil, fmt.Errorf("javascript resolver must return a JSON value")
	}
	return []byte(value.String()), nil
}
