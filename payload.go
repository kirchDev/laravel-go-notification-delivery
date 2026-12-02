package delivery

import "encoding/json"

// Action is one button on a notification: what it does, with what, and what
// it is called.
type Action struct {
	// Name is the action key the frontend dispatches on.
	Name string `json:"name"`
	// Payload holds the action's arguments.
	Payload map[string]any `json:"payload"`
	// Label is a translation key rather than a rendered string: the inbox
	// translates in the frontend, so a language switch takes effect without a
	// reload.
	Label string `json:"label"`
}

// Payload is the body of a notification: a translation key, its arguments and
// its actions.
//
// Two of its fields are not stored with the row, because they are facts about
// one delivery rather than about the notification:
//
//   - PublicID is the stored row's key, so a frontend can merge a live message
//     with the list it already loaded instead of showing it twice.
//   - Announce is the gate chain's verdict for [Live]: whether this delivery
//     interrupts with a toast, or only updates the bell.
type Payload struct {
	// Name is a translation key. The inbox resolves it in the frontend, and
	// mail on the server in the recipient's locale.
	Name string `json:"name"`
	// Payload holds the translation's arguments.
	Payload map[string]any `json:"payload"`
	// Actions are the notification's buttons.
	Actions []Action `json:"actions"`
	// PublicID is the stored row's key, or nil before it is stored.
	PublicID *string `json:"publicId"`
	// Announce reports whether the delivery shows a toast.
	Announce bool `json:"announce"`
}

// stored is the part of a payload a row keeps. Empty arguments are written as
// an object and empty actions as a list, so every reader sees one shape.
type stored struct {
	Name    string         `json:"name"`
	Payload map[string]any `json:"payload"`
	Actions []Action       `json:"actions"`
}

func (p Payload) stored() ([]byte, error) {
	s := stored{Name: p.Name, Payload: p.Payload, Actions: make([]Action, 0, len(p.Actions))}
	if s.Payload == nil {
		s.Payload = map[string]any{}
	}
	for _, action := range p.Actions {
		if action.Payload == nil {
			action.Payload = map[string]any{}
		}
		s.Actions = append(s.Actions, action)
	}

	return json.Marshal(s)
}

// forDelivery returns the payload as one concrete delivery: identified, and
// told whether to interrupt.
func (p Payload) forDelivery(publicID string, announce bool) Payload {
	p.PublicID = &publicID
	p.Announce = announce

	return p
}

// UnmarshalJSON reads a payload leniently. A row is read back long after it
// was written, possibly by another application sharing the table, so a field
// that lost its shape reads as empty rather than failing the whole inbox.
// That covers an empty argument list stored as [] rather than {}.
func (p *Payload) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil {
		*p = Payload{}

		return nil
	}

	*p = Payload{Name: stringField(fields["name"]), Payload: objectField(fields["payload"])}
	var actions []json.RawMessage
	if json.Unmarshal(fields["actions"], &actions) == nil {
		for _, raw := range actions {
			// An action that is not an object at all is dropped rather than
			// read as an empty button.
			var fields map[string]json.RawMessage
			if json.Unmarshal(raw, &fields) != nil {
				continue
			}
			var action Action
			_ = json.Unmarshal(raw, &action)
			p.Actions = append(p.Actions, action)
		}
	}
	if id := stringField(fields["publicId"]); id != "" {
		p.PublicID = &id
	}
	_ = json.Unmarshal(fields["announce"], &p.Announce)

	return nil
}

// UnmarshalJSON reads an action leniently, for the same reason as
// [Payload.UnmarshalJSON].
func (a *Action) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil {
		*a = Action{}

		return nil
	}
	*a = Action{
		Name:    stringField(fields["name"]),
		Payload: objectField(fields["payload"]),
		Label:   stringField(fields["label"]),
	}

	return nil
}

func stringField(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}

	return s
}

func objectField(raw json.RawMessage) map[string]any {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return map[string]any{}
	}

	return m
}

// MarshalJSON writes the payload as a frontend reads it: empty arguments as
// an object and empty actions as a list, never as null.
func (p Payload) MarshalJSON() ([]byte, error) {
	type plain Payload
	out := plain(p)
	if out.Payload == nil {
		out.Payload = map[string]any{}
	}
	actions := make([]Action, 0, len(out.Actions))
	for _, action := range out.Actions {
		if action.Payload == nil {
			action.Payload = map[string]any{}
		}
		actions = append(actions, action)
	}
	out.Actions = actions

	return json.Marshal(out)
}
