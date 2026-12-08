package http

import (
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"

	"go.putnami.dev/inject"
	"go.putnami.dev/protocol/features/spectest"
)

// typedGreeter is an interface dependency: a typed handler receives the
// provider's value through it, as a reflective one does.
type typedGreeter interface{ Greet() string }

type englishGreeter struct{}

func (englishGreeter) Greet() string { return "hello" }

type typedQuote struct{ text string }

func typedContainer(t testing.TB, providers ...inject.Registration) *inject.ContainerContext {
	t.Helper()
	cc := inject.NewContainerContext("typed")
	for _, p := range providers {
		if err := cc.Register(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := cc.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cc.Close() })
	return cc
}

func TestInjectTyped_PassesEachSingletonInOrder(t *testing.T) {
	spectest.Proves(t, "go/http-services", "typed-injected-handlers", "a-typed-handler-resolves-as-inject-does")
	cc := typedContainer(t,
		inject.AutoProvide(newTestService),
		inject.AutoProvide(func() typedGreeter { return englishGreeter{} }),
		inject.AutoProvide(func() *typedQuote { return &typedQuote{text: "q"} }),
		inject.AutoProvide(func() *liveDependency { return &liveDependency{name: "live"} }),
	)

	var got []string
	handlers := []*InjectedHandler{
		Inject1(func(svc *testService, _ *Context) *Response {
			got = append(got, svc.Name)
			return NoContent()
		}),
		Inject2(func(svc *testService, g typedGreeter, _ *Context) *Response {
			got = append(got, svc.Name+","+g.Greet())
			return NoContent()
		}),
		Inject3(func(svc *testService, g typedGreeter, q *typedQuote, _ *Context) *Response {
			got = append(got, svc.Name+","+g.Greet()+","+q.text)
			return NoContent()
		}),
		Inject4(func(svc *testService, g typedGreeter, q *typedQuote, d *liveDependency, _ *Context) *Response {
			got = append(got, svc.Name+","+g.Greet()+","+q.text+","+d.name)
			return NoContent()
		}),
	}
	for _, ih := range handlers {
		if err := ih.Finalize(cc); err != nil {
			t.Fatal(err)
		}
		resp := ih.Handle(NewContext(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil)))
		if resp == nil || resp.Status != 204 {
			t.Fatalf("response %+v, want 204", resp)
		}
	}
	want := []string{"test-svc", "test-svc,hello", "test-svc,hello,q", "test-svc,hello,q,live"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("handlers received %q, want %q", got, want)
	}
}

func TestInjectTyped_DeclaresTheSameDependenciesAsInject(t *testing.T) {
	spectest.Proves(t, "go/http-services", "typed-injected-handlers", "a-typed-handler-resolves-as-inject-does")
	typed := Inject2(func(_ *testService, _ typedGreeter, _ *Context) *Response { return nil })
	reflective := Inject(func(_ *testService, _ typedGreeter, _ *Context) *Response { return nil })
	if !reflect.DeepEqual(typed.DependencyTokens(), reflective.DependencyTokens()) {
		t.Fatalf("typed tokens %v, reflective tokens %v", typed.DependencyTokens(), reflective.DependencyTokens())
	}
}

func TestInjectTyped_ResolvesAScopedDependencyPerRequest(t *testing.T) {
	spectest.Proves(t, "go/http-services", "typed-injected-handlers", "a-typed-handler-resolves-as-inject-does")
	scopedSeq = 0
	cc := typedContainer(t, inject.AutoProvide(newTestService), inject.AutoProvideScoped(newScopedCounter))
	var ids []int
	ih := Inject2(func(svc *testService, counter *scopedCounter, _ *Context) *Response {
		ids = append(ids, counter.ID)
		return JSON(map[string]any{"name": svc.Name, "id": counter.ID})
	})
	if err := ih.Finalize(cc); err != nil {
		t.Fatal(err)
	}

	for range 2 {
		scope, err := cc.CreateScope()
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("GET", "/", nil)
		r = r.WithContext(scope.Context(r.Context()))
		if resp := ih.Handle(NewContext(httptest.NewRecorder(), r)); resp == nil || resp.Status != 200 {
			t.Fatalf("response %+v, want 200", resp)
		}
		_ = scope.Close()
	}
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatalf("two requests saw scoped ids %v, want two distinct ids", ids)
	}
}

func TestInjectTyped_AScopedFailureAnswersAGeneric500(t *testing.T) {
	cc := typedContainer(t, inject.AutoProvideScoped(newScopedCounter))
	ih := Inject1(func(counter *scopedCounter, _ *Context) *Response {
		return JSON(map[string]int{"id": counter.ID})
	})
	if err := ih.Finalize(cc); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	resp := ih.Handle(NewContext(w, httptest.NewRequest("GET", "/", nil)))
	if resp == nil || resp.Status != 500 {
		t.Fatalf("response %+v, want 500", resp)
	}
}

func TestInjectTyped_LazyContainerResolvesSingletonsOnCall(t *testing.T) {
	var built atomic.Int32
	cc := inject.NewContainerContext("lazy")
	if err := cc.Register(inject.AutoProvide(workingLiveDependency(&built))); err != nil {
		t.Fatal(err)
	}
	if err := cc.StartLazy(); err != nil {
		t.Fatal(err)
	}
	defer cc.Close()

	ih := Inject1(func(dep *liveDependency, _ *Context) *Response {
		return JSON(map[string]string{"name": dep.name})
	})
	if err := ih.Finalize(cc); err != nil {
		t.Fatal(err)
	}
	if got := built.Load(); got != 0 {
		t.Fatalf("finalize on a lazy container built the dependency %d time(s), want 0", got)
	}
	for range 2 {
		resp := ih.Handle(NewContext(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil)))
		if resp == nil || resp.Status != 200 {
			t.Fatalf("response %+v, want 200", resp)
		}
	}
	if got := built.Load(); got != 1 {
		t.Fatalf("singleton built %d time(s) across two calls, want 1", got)
	}
}

func TestInjectTyped_ANilDependencyIsTheZeroValue(t *testing.T) {
	cc := typedContainer(t, inject.AutoProvide(func() typedGreeter { return nil }))
	called := false
	ih := Inject1(func(g typedGreeter, _ *Context) *Response {
		called = true
		if g != nil {
			t.Errorf("dependency %v, want nil", g)
		}
		return NoContent()
	})
	if err := ih.Finalize(cc); err != nil {
		t.Fatal(err)
	}
	ih.Handle(NewContext(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil)))
	if !called {
		t.Fatal("handler not called")
	}
}

func TestInjectTyped_ServesAnEndpointContext(t *testing.T) {
	cc := typedContainer(t, inject.AutoProvide(newTestService))
	ih := Inject1(func(svc *testService, ctx *EndpointContext) *Response {
		return JSON(map[string]string{"name": svc.Name, "path": ctx.Request.URL.Path})
	})
	if err := ih.Finalize(cc); err != nil {
		t.Fatal(err)
	}
	ectx := &EndpointContext{Context: NewContext(httptest.NewRecorder(), httptest.NewRequest("GET", "/e", nil))}
	if resp := ih.HandleEndpoint(ectx); resp == nil || resp.Status != 200 {
		t.Fatalf("response %+v, want 200", resp)
	}
}

func TestInjectTyped_PanicsBeforeFinalize(t *testing.T) {
	ih := Inject1(func(_ *testService, _ *Context) *Response { return nil })
	defer func() {
		if recover() == nil {
			t.Fatal("a call before finalization did not panic")
		}
	}()
	ih.Handle(NewContext(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil)))
}

func TestInjectTyped_RefusesAContextAsADependency(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("a *Context dependency did not panic")
		}
	}()
	Inject1(func(_ *Context, _ *Context) *Response { return nil })
}

func TestInjectTyped_FailsFinalizeOnAMissingProvider(t *testing.T) {
	cc := typedContainer(t)
	ih := Inject1(func(_ *testService, _ *Context) *Response { return nil })
	if err := ih.Finalize(cc); err == nil {
		t.Fatal("finalize without a provider succeeded")
	}
}

// TestInjectTyped_CallAllocatesNothing pins the typed call: a handler with
// two singletons runs without an allocation. The reflective call of Inject
// allocates its result slice.
func TestInjectTyped_CallAllocatesNothing(t *testing.T) {
	spectest.Proves(t, "go/http-services", "typed-injected-handlers", "a-typed-call-allocates-nothing")
	cc := typedContainer(t,
		inject.AutoProvide(newTestService),
		inject.AutoProvide(func() typedGreeter { return englishGreeter{} }),
	)
	done := NoContent()
	typed := Inject2(func(_ *testService, _ typedGreeter, _ *Context) *Response { return done })
	if err := typed.Finalize(cc); err != nil {
		t.Fatal(err)
	}
	ctx := NewContext(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))

	if got := testing.AllocsPerRun(100, func() { typed.Handle(ctx) }); got != 0 {
		t.Fatalf("typed call allocates %.0f object(s), want 0", got)
	}
}

type namedStrings []string

func TestInjectTyped_PassesAnAssignableValueAsInjectDoes(t *testing.T) {
	cc := typedContainer(t, inject.ProvideValue(inject.TokenOf[[]string](), namedStrings{"a", "b"}))
	var got []string
	ih := Inject1(func(s []string, _ *Context) *Response {
		got = s
		return NoContent()
	})
	if err := ih.Finalize(cc); err != nil {
		t.Fatal(err)
	}
	ih.Handle(NewContext(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil)))
	if !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("handler received %v, want [a b]", got)
	}
}

func TestInjectTyped_SingletonsOnlyNeedNoRequestScope(t *testing.T) {
	cc := typedContainer(t, inject.AutoProvide(newTestService))
	ih := Inject1(func(_ *testService, _ *EndpointContext) *Response { return NoContent() })
	if err := ih.Finalize(cc); err != nil {
		t.Fatal(err)
	}
	if resp := ih.HandleEndpoint(&EndpointContext{}); resp == nil || resp.Status != 204 {
		t.Fatalf("response %+v, want 204", resp)
	}
}

func TestInjectTyped_EachScopedFailureAnswers500(t *testing.T) {
	cc := typedContainer(t, inject.AutoProvide(newTestService), inject.AutoProvideScoped(newScopedCounter))
	handlers := map[string]*InjectedHandler{
		"Inject2": Inject2(func(_ *testService, _ *scopedCounter, _ *Context) *Response { return NoContent() }),
		"Inject3": Inject3(func(_ *testService, _ *testService, _ *scopedCounter, _ *Context) *Response { return NoContent() }),
		"Inject4": Inject4(func(_ *testService, _ *testService, _ *testService, _ *scopedCounter, _ *Context) *Response {
			return NoContent()
		}),
	}
	for name, ih := range handlers {
		if err := ih.Finalize(cc); err != nil {
			t.Fatal(name, err)
		}
		resp := ih.Handle(NewContext(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil)))
		if resp == nil || resp.Status != 500 {
			t.Fatalf("%s: response %+v, want 500", name, resp)
		}
	}
	first := map[string]*InjectedHandler{
		"Inject2": Inject2(func(_ *scopedCounter, _ *testService, _ *Context) *Response { return NoContent() }),
		"Inject3": Inject3(func(_ *testService, _ *scopedCounter, _ *testService, _ *Context) *Response { return NoContent() }),
		"Inject4": Inject4(func(_ *scopedCounter, _ *testService, _ *testService, _ *testService, _ *Context) *Response {
			return NoContent()
		}),
		"Inject4c": Inject4(func(_ *testService, _ *testService, _ *scopedCounter, _ *testService, _ *Context) *Response {
			return NoContent()
		}),
	}
	for name, ih := range first {
		if err := ih.Finalize(cc); err != nil {
			t.Fatal(name, err)
		}
		resp := ih.Handle(NewContext(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil)))
		if resp == nil || resp.Status != 500 {
			t.Fatalf("%s: response %+v, want 500", name, resp)
		}
	}
}

func TestInjectTyped_RefusesANilHandler(t *testing.T) {
	for name, build := range map[string]func(){
		"Inject1": func() { Inject1[*testService, *Context](nil) },
		"Inject2": func() { Inject2[*testService, *testService, *Context](nil) },
		"Inject3": func() { Inject3[*testService, *testService, *testService, *Context](nil) },
		"Inject4": func() { Inject4[*testService, *testService, *testService, *testService, *Context](nil) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s(nil) did not panic", name)
				}
			}()
			build()
		}()
	}
}

func TestInjectTyped_PanicsOnTheWrongRequestContext(t *testing.T) {
	cc := typedContainer(t, inject.AutoProvide(newTestService))
	ih := Inject1(func(_ *testService, _ *EndpointContext) *Response { return NoContent() })
	if err := ih.Finalize(cc); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("an endpoint handler served as a plain route did not panic")
		}
	}()
	ih.Handle(NewContext(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil)))
}
