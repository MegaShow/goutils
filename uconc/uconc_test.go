package uconc

import (
	"strings"
	"sync"
	"testing"
	"time"

	"go.icytown.com/utils/internal/assert"
)

func TestGo(t *testing.T) {
	t.Parallel()

	t.Run("async", func(t *testing.T) {
		t.Parallel()
		start, done := make(chan struct{}), make(chan struct{})
		Go(func() {
			<-start
			close(done)
		}, func(any, []byte) { t.Error("handler called without panic") })
		close(start)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("function did not run")
		}
	})

	for _, tc := range []struct {
		name string
		fn   func()
	}{
		{name: "panic", fn: func() { panic("test panic") }},
		{name: "nil_panic", fn: func() { panic(nil) }},
		{name: "nil_function"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			done := make(chan struct{})
			var order []int
			var values []any
			var stacks []string
			Go(tc.fn,
				func(x any, stack []byte) {
					order = append(order, 1)
					values = append(values, x)
					stacks = append(stacks, string(stack))
				},
				nil,
				func(x any, stack []byte) {
					order = append(order, 2)
					values = append(values, x)
					stacks = append(stacks, string(stack))
				},
				func(x any, stack []byte) {
					order = append(order, 3)
					values = append(values, x)
					stacks = append(stacks, string(stack))
				},
				func(any, []byte) { close(done) },
			)
			select {
			case <-done:
				assert.Equal(t, []int{1, 2, 3}, order)
				assert.Equal(t, 3, len(values))
				assert.Equal(t, 3, len(stacks))
				for _, stack := range stacks {
					assert.Equal(t, stacks[0], stack)
					assert.True(t, strings.Contains(stack, "uconc/uconc.go:"))
					if tc.fn != nil {
						assert.True(t, strings.Contains(stack, "uconc/uconc_test.go:"))
					}
					assert.True(t, strings.Contains(stack, "panic("))
				}
				for _, value := range values {
					assert.NotNil(t, value)
					assert.Equal(t, values[0], value)
					if tc.name == "panic" {
						assert.Equal(t, any("test panic"), value)
					}
				}
			case <-time.After(3 * time.Second):
				t.Fatal("panic handlers did not complete")
			}
		})
	}

	t.Run("no_handlers", func(t *testing.T) {
		t.Parallel()
		var wg sync.WaitGroup
		wg.Add(1)
		Go(func() {
			defer wg.Done()
			panic("ignored panic")
		})
		wg.Wait()
	})
}
