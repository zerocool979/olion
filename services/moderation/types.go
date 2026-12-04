package main

import "time"

// Report is a moderation.reports row. Reporter identity is never serialized.
type Report struct {
	ID             string
	ReporterID     string
	ReporterRef    string
	TargetType     string
	TargetID       string
	TargetExcerpt  string
	ReasonCode     string
	Detail         *string
	Status         string
	ResolvedBy     *string
	ResolvedAt     *time.Time
	ResolutionNote *string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Action is a moderation.moderation_actions row.
type Action struct {
	ID                   string
	ActionType           string
	TargetType           string
	TargetID             string
	ReportID             *string
	ModeratorID          string
	ModeratorRef         string
	ModeratorPseudonymID string
	ModeratorHandle      string
	ReasonCode           *string
	Note                 *string
	CreatedAt            time.Time
}

// Cursor mirrors the shared opaque cursor.
type Cursor struct {
	CreatedAt time.Time
	ID        string
}

// ReportFilter is the moderation queue query.
type ReportFilter struct {
	Status     string
	TargetType string
	Limit      int
	Cursor     Cursor
}

// ActionFilter is the audit query.
type ActionFilter struct {
	TargetType string
	TargetID   string
	ActionType string
	Limit      int
	Cursor     Cursor
}

// ContentSnapshot is the subset returned by Discussion's internal endpoint.
type ContentSnapshot struct {
	TargetType string `json:"target_type"`
	TargetID   string `json:"target_id"`
	AuthorRef  string `json:"author_ref"`
	Excerpt    string `json:"excerpt"`
	IsHidden   bool   `json:"is_hidden"`
}
