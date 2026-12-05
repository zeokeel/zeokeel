status: done

# PARITY — packages/util/deque

DSH: `packages/util/deque` (`@deepseek-ai/dsh-deque` v0.2.3-alpha.3)

| DSH file | Go file |
| --- | --- |
| `src/index.ts` | `index.go` |
| `tests/deque.spec.ts` | `index_test.go` |
| `benchmarks/drain.ts` | — (benchmark, not ported) |

## Deviations

1. `PopFront` returns `(T, bool)` instead of `T | undefined`. The zero value `Deque[T]{}` is usable;
   `New[T]()` preallocates the 16-slot buffer like the DSH constructor. Not goroutine-safe (DSH is
   single-threaded).
