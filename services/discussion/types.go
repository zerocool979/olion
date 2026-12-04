package main

import "time"

// Category is a discussion.categories row.
type Category struct {
	ID          string
	Name        string
	Slug        string
	Description *string
	Color       *string
	BorderColor *string
	ParentID    *string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// CategoryNode is the public tree node.
type CategoryNode struct {
	Category
	Children []*CategoryNode
}

// Discussion is a discussion.discussions row.
type Discussion struct {
	ID           string
	CategoryID   string
	AuthorID     string
	AuthorRef    string
	PseudonymID  string
	AuthorHandle string
	Title        string
	Content      string
	Mode         string
	Discipline   string
	ViewCount    int
	Score        int
	CommentCount int
	IsHidden     bool
	HiddenAt     *time.Time
	DeletedAt    *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// DiscussionView adds the joined category and viewer vote.
type DiscussionView struct {
	Discussion
	CategorySlug string
	CategoryName string
	MyVote       int
}

// Comment is a discussion.comments row.
type Comment struct {
	ID           string
	DiscussionID string
	ParentID     *string
	Depth        int
	AuthorID     string
	AuthorRef    string
	PseudonymID  string
	AuthorHandle string
	Content      string
	Score        int
	IsHidden     bool
	HiddenAt     *time.Time
	DeletedAt    *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// CommentView adds the viewer vote and the parent discussion visibility.
type CommentView struct {
	Comment
	MyVote            int
	DiscussionHidden  bool
	DiscussionDeleted bool
}

// DiscussionFilter is the public list query.
type DiscussionFilter struct {
	CategorySlug string
	Query        string
	Sort         string
	PseudonymID  string
	Visibility   string
	ViewerID     string
	Staff        bool
	Limit        int
	Cursor       Cursor
}

// CommentFilter is the public comment list query.
type CommentFilter struct {
	DiscussionID *string
	ParentID     *string
	TopLevelOnly bool
	PseudonymID  string
	Visibility   string
	ViewerID     string
	Staff        bool
	Limit        int
	Cursor       Cursor
}

// Cursor mirrors the shared opaque cursor without importing it into SQL code.
type Cursor struct {
	CreatedAt time.Time
	ID        string
	Score     *int64
}

// ContentSnapshot is the moderation-facing internal projection.
type ContentSnapshot struct {
	TargetType string `json:"target_type"`
	TargetID   string `json:"target_id"`
	AuthorRef  string `json:"author_ref"`
	Excerpt    string `json:"excerpt"`
	IsHidden   bool   `json:"is_hidden"`
}

// VoteResult is the public vote response.
type VoteResult struct {
	TargetID string `json:"target_id"`
	Value    int    `json:"value"`
	Score    int    `json:"score"`
}
