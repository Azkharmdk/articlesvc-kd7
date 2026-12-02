package repository

import "errors"

var (
	// ErrAuthorNotFound indicates the referenced author_id does not exist.
	ErrAuthorNotFound = errors.New("author not found")
	// ErrArticleNotFound indicates no article exists with the given id.
	ErrArticleNotFound = errors.New("article not found")
	// ErrDuplicateArticleID indicates an insert collided with an existing article primary key.
	ErrDuplicateArticleID = errors.New("article id already exists")
)
