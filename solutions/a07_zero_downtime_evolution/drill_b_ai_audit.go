package a07evolution

import json "encoding/json/v2"

// MigrateEventsJSON accepts a JSON array of EventEnvelope objects, upcasts all
// "order.created" events to targetVersion while preserving all unknown
// forward-compatible extension fields, and returns canonical deterministic JSON
// bytes serialized via encoding/json/v2.
func MigrateEventsJSON(raw []byte, targetVersion int) ([]byte, error) {
	var events []EventEnvelope
	if err := json.Unmarshal(raw, &events); err != nil {
		return nil, err
	}

	reg := DefaultOrderRegistry()
	migrated := make([]EventEnvelope, 0, len(events))
	for _, ev := range events {
		if ev.EventType != "order.created" {
			migrated = append(migrated, cloneEnvelope(ev))
			continue
		}
		upcasted, err := reg.UpcastTo(ev, targetVersion)
		if err != nil {
			return nil, err
		}
		migrated = append(migrated, upcasted)
	}

	return json.Marshal(migrated, json.Deterministic(true))
}
