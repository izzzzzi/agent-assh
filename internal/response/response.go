package response

import "encoding/json"

type OK map[string]any

type Error struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error"`
	Message string `json:"message,omitempty"`
	Hint    string `json:"hint,omitempty"`
	SID     string `json:"sid,omitempty"`
	Seq     int    `json:"seq,omitempty"`
	JobID   string `json:"job_id,omitempty"`
}

func Marshal(v any) ([]byte, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return append(body, '\n'), nil
}

func MarshalError(code, message, hint string) ([]byte, error) {
	return Marshal(Error{OK: false, Error: code, Message: message, Hint: hint})
}
