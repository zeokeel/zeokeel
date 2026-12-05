// Port of DSH packages/todo/tool-todo/src/types.ts (and src/client.ts, a
// type-only re-export with no Go counterpart).

package tooltodo

// TodoStatus is a TodoItem lifecycle state.
type TodoStatus string

// The three statuses, in DSH declaration order.
const (
	StatusPending    TodoStatus = "pending"
	StatusInProgress TodoStatus = "in_progress"
	StatusCompleted  TodoStatus = "completed"
)

// TodoItem is one entry of an agent's todo list — the unit of the
// `todo/write` whole-list snapshot. The list is replaced wholesale on every
// write (last-write-wins), so entries need no stable identity.
type TodoItem struct {
	// Content is what this task is — a short imperative line.
	Content string `json:"content"`
	// Status is the lifecycle state.
	Status TodoStatus `json:"status"`
}

// EventTodoWrite is the `todo/write` Session event type: whole-list snapshot,
// log-only UI state.
const EventTodoWrite = "todo/write"

// TodoWriteData is the `todo/write` payload.
type TodoWriteData struct {
	Todos []TodoItem `json:"todos"`
}

// ProjectionKey is the `todos` SessionProjectionMap key: the latest whole
// list, or null before the first write (excluded from Session summaries).
const ProjectionKey = "todos"
