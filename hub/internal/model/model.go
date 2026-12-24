// Package model holds the plain data types shared by validation, storage and the HTTP layer.
//
// Conventions that mirror the wire format:
//   - an empty string in AskInput means "not given" (the Node hub used undefined);
//   - nullable stored values are pointers, so JSON null and "absent" stay distinguishable.
package model

// Action is what an approval asks permission for, in the cleaned form a human reads.
type Action struct {
	Kind    string `json:"kind"`
	Tool    string `json:"tool,omitempty"`
	Command string `json:"command,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// RawAction is the action as the agent sent it. The payload hash is computed on this, before any redaction.
type RawAction struct {
	Kind    string
	Tool    string
	Command string
	Cwd     string
	Detail  string
}

// Option is one button.
type Option struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Effect      string `json:"effect,omitempty"` // approval only: allow | deny
	Scope       string `json:"scope,omitempty"`  // allow options: "once"
	Stop        bool   `json:"stop,omitempty"`   // deny options: also stop the agent
	Style       string `json:"style,omitempty"`  // primary | neutral | destructive
	Auth        string `json:"auth"`             // none | unlock | biometric | app_only
}

// TextSpec constrains a free-text answer.
type TextSpec struct {
	MaxLen  int    `json:"max_len"`
	MinLen  int    `json:"min_len"`
	Pattern string `json:"pattern,omitempty"`
}

// Spec is the type-specific part of a question: {multi,min,max} for choices, {text:{…}} for text.
type Spec struct {
	Multi *bool     `json:"multi,omitempty"`
	Min   *int      `json:"min,omitempty"`
	Max   *int      `json:"max,omitempty"`
	Text  *TextSpec `json:"text,omitempty"`
}

// Answer is a human's (or the system's) resolution of an ask, as stored and as sent back to the agent.
type Answer struct {
	Action    string   `json:"action"` // accept | decline | defer
	Comment   *string  `json:"comment"`
	OptionIDs []string `json:"option_ids"`
	Text      *string  `json:"text"`
	Reason    *string  `json:"reason"`
	Stop      bool     `json:"stop"`
	By        string   `json:"by,omitempty"`
	Via       string   `json:"via,omitempty"`
	At        string   `json:"at,omitempty"`
	Human     bool     `json:"human"`
	Late      bool     `json:"late"`
	DeviceID  string   `json:"device_id,omitempty"`
	Idem      string   `json:"idem,omitempty"`
}

// LateAnswer is an answer that arrived after the ask was already over; it is audit only and never takes effect.
type LateAnswer struct {
	At       string `json:"at"`
	DeviceID string `json:"device_id"`
	Action   string `json:"action"`
}

// AskInput is a validated, cleaned request to create an ask (what validate.Ask returns).
type AskInput struct {
	Type            string
	Source          string
	Title           string
	Body            string // "" = none
	Risk            string
	Action          *Action
	PayloadHash     string // "" = none
	Options         []Option
	Spec            *Spec
	AllowComment    bool
	Thread          string
	Replaces        string
	IdemKey         string
	Corr            string
	Challenge       string
	Meta            map[string]any
	Flags           []string
	Mode            string // wait | async
	RequireDelivery bool
	TTLSec          int
	MaxTotalSec     int
	PushAfterSec    *int
}

// Ask is a stored ask with its JSON columns decoded.
type Ask struct {
	ID              string
	UserID          string
	KeyID           string
	Type            string
	Source          string
	Status          string
	StatusReason    *string
	Version         int
	Seq             int64
	Title           string
	Body            *string
	Risk            string
	Action          *Action
	Options         []Option
	Spec            *Spec
	AllowComment    bool
	Thread          *string
	Replaces        *string
	IdemKey         *string
	PayloadHash     *string
	Corr            *string
	Challenge       *string
	BindingCode     string
	Nonce           string
	Meta            map[string]any
	Flags           []string
	Mode            string
	RequireDelivery bool
	TTLSec          int
	MaxTotalSec     int
	PushAfterSec    int
	CreatedAt       int64
	ExpiresAt       int64
	PushAt          int64
	PushedAt        *int64
	RemindedAt      *int64
	DeliveredAt     *int64
	SeenAt          *int64
	LeaseUntil      *int64
	AckedAt         *int64
	ResolvedAt      *int64
	Answer          *Answer
	LateAnswers     []LateAnswer
	KeyName         *string // joined from keys; device views only
}
