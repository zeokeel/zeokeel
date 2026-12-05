// Port of DSH packages/session/session-format/src/context.ts.

package sessionformat

// EventCollector is the migration output context that expands compact runs
// into retained events (`SessionFormatEventCollector`).
type EventCollector struct {
	// Values are the events retained by this collector in source order.
	Values []Event
}

// EmitEvent retains one settled event.
func (c *EventCollector) EmitEvent(event Event) error {
	c.Values = append(c.Values, event)
	return nil
}

// EmitRun expands one compact run directly into retained events.
func (c *EventCollector) EmitRun(run EventRun) error {
	for event := range run.Expand() {
		c.Values = append(c.Values, event)
	}
	return nil
}
