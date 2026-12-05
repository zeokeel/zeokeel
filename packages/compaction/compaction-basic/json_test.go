package compactionbasic

import "encoding/json"

// jsonMarshal is the JSON helper the replay assertions share.
func jsonMarshal(value any) ([]byte, error) { return json.Marshal(value) }
