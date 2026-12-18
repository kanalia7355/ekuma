// SPDX-License-Identifier: 0BSD
// SPDX-FileCopyrightText: 2026 Hajime Hoshi

package ekuma_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/hajimehoshi/ekuma"
)

func TestRunOpValueErrorUnderOuterCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var vm ekuma.VM
		sym, err := runScript(t.Context(), &vm, "sym.js", `Symbol("s")`)
		if err != nil {
			t.Fatal(err)
		}
		obj, err := runScript(t.Context(), &vm, "obj.js", `({})`)
		if err != nil {
			t.Fatal(err)
		}

		outerCause := errors.New("outer done")
		outerCtx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)

		var symErr, objErr error
		trigger := vm.FuncOf("trigger", func(context.Context, ekuma.Value, []ekuma.Value) (any, error) {
			cancel(outerCause)
			synctest.Wait()
			_, symErr = sym.Invoke(context.Background())
			_, objErr = obj.Invoke(context.Background())
			return nil, nil
		})

		_, err = trigger.Invoke(outerCtx)
		if !errors.Is(err, outerCause) {
			t.Errorf("outer Invoke err = %v, want %v", err, outerCause)
		}
		var ve *ekuma.ValueError
		if !errors.As(symErr, &ve) || ve.Type != ekuma.TypeSymbol {
			t.Errorf("sym.Invoke err = %v, want *ValueError with TypeSymbol", symErr)
		}
		ve = nil
		if !errors.As(objErr, &ve) || ve.Type != ekuma.TypeObject {
			t.Errorf("obj.Invoke err = %v, want *ValueError with TypeObject", objErr)
		}
	})
}

func TestArrayBufferNonNilBytes(t *testing.T) {
	var vm ekuma.VM
	for _, tc := range []struct {
		name string
		buf  ekuma.Value
	}{
		{
			name: "VMNewArrayBufferNil",
			buf:  vm.NewArrayBuffer(nil),
		},
		{
			name: "RealmNewArrayBufferNil",
			buf:  vm.NewRealm().NewArrayBuffer(nil),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := ekuma.ArrayBufferBytes(tc.buf)
			if b == nil {
				t.Error("ArrayBufferBytes = nil, want non-nil empty slice")
			}
			if len(b) != 0 {
				t.Errorf("len(ArrayBufferBytes) = %d, want 0", len(b))
			}
		})
	}

	t.Run("SliceToImmutableEmpty", func(t *testing.T) {
		v, err := runScript(t.Context(), &vm, "ab.js", `new ArrayBuffer(4).sliceToImmutable(2, 2)`)
		if err != nil {
			t.Fatal(err)
		}
		b := ekuma.ArrayBufferBytes(v)
		if b == nil {
			t.Error("sliceToImmutable(2, 2) ArrayBufferBytes = nil, want non-nil empty slice")
		}
		if len(b) != 0 {
			t.Errorf("len(ArrayBufferBytes) = %d, want 0", len(b))
		}
	})
}

func TestCallbackErrorMatch(t *testing.T) {
	var vm, other ekuma.VM
	local := vm.Global()
	foreign := other.Global()
	f := vm.FuncOf("fail", func(context.Context, ekuma.Value, []ekuma.Value) (any, error) {
		return foreign, errors.Join(&ekuma.ScriptError{
			Value: local,
		}, &ekuma.ScriptError{
			Value: foreign,
		})
	})
	_, err := f.Invoke(t.Context())
	if se, ok := errors.AsType[*ekuma.ScriptError](err); !ok || !se.Value.Equal(local) {
		t.Errorf("Invoke returned %v, want first exception", err)
	}
	dep := other.NewSyntheticModule("dep", nil)
	vm.SetModuleLoader(func(context.Context, ekuma.ModuleRequest) (*ekuma.Module, error) {
		return dep, errors.Join(errors.New("load"), &ekuma.SyntaxError{
			Message: "invalid",
		})
	})
	m, err := vm.ParseModule(t.Context(), "main", "import 'dep'")
	if err != nil {
		t.Fatal(err)
	}
	err = m.LoadRequestedModules(t.Context())
	se, ok := errors.AsType[*ekuma.ScriptError](err)
	if !ok {
		t.Fatalf("LoadRequestedModules returned %v", err)
	}
	ctor, err := vm.Global().Get(t.Context(), "SyntaxError")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := se.Value.InstanceOf(t.Context(), ctor); !ok || err != nil {
		t.Errorf("expected SyntaxError, got %v (%v)", se.Value, err)
	}
}

func TestForeignExceptionUnwindsOnlyCallee(t *testing.T) {
	var caller, callee ekuma.VM
	foreign := caller.Global()
	fail := callee.FuncOf("fail", func(context.Context, ekuma.Value, []ekuma.Value) (any, error) {
		return nil, asScriptError{
			se: &ekuma.ScriptError{
				Value: foreign,
			},
		}
	})
	f := caller.FuncOf("f", func(ctx context.Context, _ ekuma.Value, _ []ekuma.Value) (any, error) {
		assertForeignPanic(t, recoverHostPanic(func() { fail.Invoke(ctx) }))
		return 42, nil
	})
	if v, err := f.Invoke(t.Context()); err != nil || v.Float() != 42 {
		t.Errorf("Invoke = %v, %v", v, err)
	}
	checkUnusable(t, func() { callee.Global() })
}

func TestContainerValidationOrder(t *testing.T) {
	var vm, other, bad ekuma.VM
	first, last := other.Global(), bad.Global()
	poisonVM(t, &bad)
	assertForeignPanic(t, recoverHostPanic(func() { vm.ValueOf([]any{first, last}) }))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := vm.Global().Set(ctx, "x", []any{first}); !errors.Is(err, context.Canceled) {
		t.Errorf("Set returned %v", err)
	}
	assertVMUsable(t, &other)
}

func TestSymbolPropertyOperations(t *testing.T) {
	var vm ekuma.VM
	ctx := t.Context()
	sym, err := runScript(ctx, &vm, "sym.js", `Symbol("description")`)
	if err != nil {
		t.Fatal(err)
	}

	desc, err := sym.Get(ctx, "description")
	if err != nil {
		t.Fatalf("sym.Get(description) err = %v", err)
	}
	if got := desc.String(); got != "description" {
		t.Errorf("sym.Get(description) = %q, want %q", got, "description")
	}

	str, err := sym.Call(ctx, "toString")
	if err != nil {
		t.Fatalf("sym.Call(toString) err = %v", err)
	}
	if got := str.String(); got != "Symbol(description)" {
		t.Errorf("sym.Call(toString) = %q, want %q", got, "Symbol(description)")
	}

	assertTypeError := func(name string, err error) {
		t.Helper()
		var se *ekuma.ScriptError
		if !errors.As(err, &se) {
			t.Errorf("%s err = %T(%v), want *ScriptError holding a TypeError", name, err, err)
			return
		}
		nameVal, err := se.Value.Get(ctx, "name")
		if err != nil {
			t.Errorf("%s thrown value name err = %v", name, err)
			return
		}
		if got := nameVal.String(); got != "TypeError" {
			t.Errorf("%s thrown value name = %q, want %q", name, got, "TypeError")
		}
	}

	assertTypeError("sym.Set", sym.Set(ctx, "x", 1))

	obj, err := runScript(ctx, &vm, "obj.js", `({})`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = obj.InstanceOf(ctx, sym)
	assertTypeError("obj.InstanceOf(sym)", err)
}
