package core

import (
	"github.com/c4po/unstick/hub/internal/ids"
	"github.com/c4po/unstick/hub/internal/model"
)

func isoPtr(ms *int64) *string {
	if ms == nil {
		return nil
	}
	s := ids.ISO(*ms)
	return &s
}

func remaining(a *model.Ask, now int64) int64 {
	if a.Status != "pending" {
		return 0
	}
	left := a.ExpiresAt - now
	if left <= 0 {
		return 0
	}
	return (left + 999) / 1000 // ceil to whole seconds
}

// AgentView is what an AGENT sees of its own ask. No nonce (that goes to devices), no other keys' data.
type AgentView struct {
	ID              string        `json:"id"`
	Type            string        `json:"type"`
	Status          string        `json:"status"`
	StatusReason    *string       `json:"status_reason"`
	Version         int           `json:"version"`
	BindingCode     string        `json:"binding_code"`
	Risk            string        `json:"risk"`
	Title           string        `json:"title"`
	PayloadHash     *string       `json:"payload_hash"`
	Thread          *string       `json:"thread"`
	CreatedAt       string        `json:"created_at"`
	ExpiresAt       string        `json:"expires_at"`
	TTLRemainingSec int64         `json:"ttl_remaining_sec"`
	Interval        int           `json:"interval,omitempty"`
	Answer          *model.Answer `json:"answer"`
}

// MakeAgentView renders an ask for its agent. interval is the poll interval in seconds (0 = the default 5), shown while pending.
func MakeAgentView(a *model.Ask, now int64, interval int) AgentView {
	v := AgentView{
		ID: a.ID, Type: a.Type, Status: a.Status, StatusReason: a.StatusReason, Version: a.Version, BindingCode: a.BindingCode,
		Risk: a.Risk, Title: a.Title, PayloadHash: a.PayloadHash, Thread: a.Thread,
		CreatedAt: ids.ISO(a.CreatedAt), ExpiresAt: ids.ISO(a.ExpiresAt), TTLRemainingSec: remaining(a, now), Answer: copyAnswer(a.Answer),
	}
	if a.Status == "pending" {
		v.Interval = interval
		if v.Interval == 0 {
			v.Interval = 5
		}
	}
	return v
}

func copyAnswer(a *model.Answer) *model.Answer {
	if a == nil {
		return nil
	}
	c := *a
	return &c
}

// Origin tells a device who sent the ask. The app shows the key name; source_claimed is what the caller CLAIMS.
type Origin struct {
	KeyName       *string `json:"key_name"`
	SourceClaimed string  `json:"source_claimed"`
	Label         string  `json:"label"`
}

// DeviceView is what a DEVICE (the phone) sees: everything needed to render and answer, including the nonce.
type DeviceView struct {
	ID              string             `json:"id"`
	Type            string             `json:"type"`
	Status          string             `json:"status"`
	StatusReason    *string            `json:"status_reason"`
	Version         int                `json:"version"`
	Seq             int64              `json:"seq"`
	Origin          Origin             `json:"origin"`
	Title           string             `json:"title"`
	Body            *string            `json:"body"`
	Risk            string             `json:"risk"`
	Action          *model.Action      `json:"action"`
	Options         []model.Option     `json:"options"`
	Spec            *model.Spec        `json:"spec"`
	AllowComment    bool               `json:"allow_comment"`
	Thread          *string            `json:"thread"`
	BindingCode     string             `json:"binding_code"`
	PayloadHash     *string            `json:"payload_hash"`
	Flags           []string           `json:"flags"`
	CreatedAt       string             `json:"created_at"`
	ExpiresAt       string             `json:"expires_at"`
	TTLRemainingSec int64              `json:"ttl_remaining_sec"`
	Nonce           string             `json:"nonce,omitempty"`
	DeliveredAt     *string            `json:"delivered_at"`
	SeenAt          *string            `json:"seen_at"`
	Answer          *model.Answer      `json:"answer"`
	LateAnswers     []model.LateAnswer `json:"late_answers,omitempty"`
}

// MakeDeviceView renders an ask for a device. a must come from a query that joined the key (KeyName).
func MakeDeviceView(a *model.Ask, now int64) DeviceView {
	label := "由 agent 自述"
	if a.KeyName != nil && *a.KeyName != "" {
		label = "由「" + *a.KeyName + "」自述"
	}
	flags := a.Flags
	if flags == nil {
		flags = []string{}
	}
	v := DeviceView{
		ID: a.ID, Type: a.Type, Status: a.Status, StatusReason: a.StatusReason, Version: a.Version, Seq: a.Seq,
		Origin: Origin{KeyName: a.KeyName, SourceClaimed: a.Source, Label: label},
		Title:  a.Title, Body: a.Body, Risk: a.Risk, Action: a.Action, Options: a.Options, Spec: a.Spec, AllowComment: a.AllowComment,
		Thread: a.Thread, BindingCode: a.BindingCode, PayloadHash: a.PayloadHash, Flags: flags,
		CreatedAt: ids.ISO(a.CreatedAt), ExpiresAt: ids.ISO(a.ExpiresAt), TTLRemainingSec: remaining(a, now),
		DeliveredAt: isoPtr(a.DeliveredAt), SeenAt: isoPtr(a.SeenAt), Answer: a.Answer,
	}
	if a.Status == "pending" {
		v.Nonce = a.Nonce
	}
	if len(a.LateAnswers) > 0 {
		v.LateAnswers = a.LateAnswers
	}
	return v
}
