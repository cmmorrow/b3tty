package session

import "time"

// JSON is a session as the API and the sessions broadcast describe
// it. It carries metadata only: never terminal output, and never the
// session's token.
type JSON struct {
	ID       string    `json:"id"`
	Nickname string    `json:"nickname"`
	Mode     Mode      `json:"mode"`
	Profile  string    `json:"profile"`
	State    State     `json:"state"`
	Attached bool      `json:"attached"`
	Created  time.Time `json:"createdAt"`
	Cols     uint16    `json:"cols"`
	Rows     uint16    `json:"rows"`
}

// NewJSON describes info for the API.
func NewJSON(info Info) JSON {
	return JSON{
		ID:       info.ID,
		Nickname: info.Nickname,
		Mode:     info.Mode,
		Profile:  info.Profile,
		State:    info.State,
		Attached: info.ClientID != "",
		Created:  info.CreatedAt.UTC(),
		Cols:     info.Cols,
		Rows:     info.Rows,
	}
}
