// Package uconc provides concurrency utilities.
//
// 包 uconc 提供并发工具
package uconc

import "runtime/debug"

// Go runs fn in a new goroutine and recovers its panics.
// After a panic, non-nil handlers receive the recovered value and stack trace
// and run in order in the same goroutine. The stack trace is shared and must not be modified.
// Panics from handlers propagate. Without handlers, the panic is ignored.
// A nil fn is treated as a panic.
//
// Go 在新的 goroutine 中执行 fn 并恢复其 panic
// 发生 panic 后，将恢复的值和堆栈传给非 nil 处理函数，并在同一 goroutine 中按顺序执行
// 堆栈由处理函数共享，不得修改；处理函数自身的 panic 正常传播
// 未提供处理函数时忽略 panic，nil fn 按 panic 处理
func Go(fn func(), panicHandlers ...func(x any, stack []byte)) {
	go func() {
		defer func() {
			if x := recover(); x != nil {
				if len(panicHandlers) > 0 {
					stack := debug.Stack()
					for _, handler := range panicHandlers {
						if handler != nil {
							handler(x, stack)
						}
					}
				}
			}
		}()
		fn()
	}()
}
