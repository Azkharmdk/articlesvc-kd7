package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/go-sql-driver/mysql"

	"articlesvc-kd7/internal/model"
)

const (
	mysqlErrDupEntry       = 1062
	mysqlErrNoReferencedFK = 1452
)

// ListParams defines the repository-level query filters after author resolution.
type ListParams struct {
	AuthorID   string
	AuthorName string
	Query      string
	Cursor     *model.Cursor
	Limit      int
}

// AuthorRepository handles standard SQL reads against the authors table.
type AuthorRepository interface {
	FindFirstIDByName(ctx context.Context, name string) (model.Author, error)
}

// ArticleRepository handles standard SQL operations against articles_kd7.
type ArticleRepository interface {
	Create(ctx context.Context, article model.Article) (model.Article, error)
	UpdateContent(ctx context.Context, input model.UpdateArticleInput) (model.Article, error)
	List(ctx context.Context, params ListParams) ([]model.Article, error)
}

// MySQLAuthorRepository implements AuthorRepository using database/sql.
type MySQLAuthorRepository struct {
	db *sql.DB
}

// NewMySQLAuthorRepository creates a new MySQLAuthorRepository.
func NewMySQLAuthorRepository(db *sql.DB) *MySQLAuthorRepository {
	return &MySQLAuthorRepository{db: db}
}

// FindFirstIDByName resolves an author name to a single author record per the Ops Brief rule:
// SELECT id FROM authors WHERE name = ? LIMIT 1.
func (r *MySQLAuthorRepository) FindFirstIDByName(ctx context.Context, name string) (model.Author, error) {
	const query = `SELECT id, name FROM authors WHERE name = ? LIMIT 1`
	var author model.Author
	err := r.db.QueryRowContext(ctx, query, name).Scan(&author.ID, &author.Name)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return model.Author{}, ErrAuthorNotFound
		}
		return model.Author{}, fmt.Errorf("find author by name: %w", err)
	}
	return author, nil
}

// MySQLArticleRepository implements ArticleRepository using database/sql.
type MySQLArticleRepository struct {
	db *sql.DB
}

// NewMySQLArticleRepository creates a new MySQLArticleRepository.
func NewMySQLArticleRepository(db *sql.DB) *MySQLArticleRepository {
	return &MySQLArticleRepository{db: db}
}

// Create inserts a new article inside a transaction after confirming the author exists.
func (r *MySQLArticleRepository) Create(ctx context.Context, article model.Article) (model.Article, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Article{}, fmt.Errorf("begin create article tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var authorName string
	err = tx.QueryRowContext(ctx, `SELECT name FROM authors WHERE id = ? LIMIT 1`, article.AuthorID).Scan(&authorName)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return model.Article{}, ErrAuthorNotFound
		}
		return model.Article{}, fmt.Errorf("lookup author %s: %w", article.AuthorID, err)
	}

	const insertSQL = `
		INSERT INTO articles_kd7 (id, author_id, title, body, created_at)
		VALUES (?, ?, ?, ?, ?)`
	if _, err := tx.ExecContext(
		ctx,
		insertSQL,
		article.ID,
		article.AuthorID,
		article.Title,
		article.Body,
		article.CreatedAt.UTC(),
	); err != nil {
		return model.Article{}, mapMySQLError(err, "insert article")
	}

	if err := tx.Commit(); err != nil {
		return model.Article{}, fmt.Errorf("commit create article tx: %w", err)
	}

	article.AuthorName = authorName
	article.CreatedAt = article.CreatedAt.UTC()
	return article, nil
}

// UpdateContent edits an article's title and body without changing created_at.
// Because InnoDB maintains ftx_articles_kd7_title_body transactionally, the search
// index is updated synchronously upon commit.
func (r *MySQLArticleRepository) UpdateContent(ctx context.Context, input model.UpdateArticleInput) (model.Article, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Article{}, fmt.Errorf("begin update article tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	const updateSQL = `
		UPDATE articles_kd7
		SET title = ?, body = ?
		WHERE id = ?`
	if _, err := tx.ExecContext(ctx, updateSQL, input.Title, input.Body, input.ID); err != nil {
		return model.Article{}, fmt.Errorf("update article %s: %w", input.ID, err)
	}

	const selectSQL = `
		SELECT a.id, a.author_id, au.name, a.title, a.body, a.created_at
		FROM articles_kd7 a
		INNER JOIN authors au ON au.id = a.author_id
		WHERE a.id = ?
		LIMIT 1`
	var updated model.Article
	err = tx.QueryRowContext(ctx, selectSQL, input.ID).Scan(
		&updated.ID,
		&updated.AuthorID,
		&updated.AuthorName,
		&updated.Title,
		&updated.Body,
		&updated.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return model.Article{}, ErrArticleNotFound
		}
		return model.Article{}, fmt.Errorf("fetch updated article %s: %w", input.ID, err)
	}

	if err := tx.Commit(); err != nil {
		return model.Article{}, fmt.Errorf("commit update article tx: %w", err)
	}

	updated.CreatedAt = updated.CreatedAt.UTC()
	return updated, nil
}

// List retrieves articles ordered by created_at DESC, id DESC using keyset pagination.
func (r *MySQLArticleRepository) List(ctx context.Context, params ListParams) ([]model.Article, error) {
	sqlStr, args := buildListQuery(params)

	rows, err := r.db.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, fmt.Errorf("list articles: %w", err)
	}
	defer rows.Close()

	articles := make([]model.Article, 0, params.Limit)
	for rows.Next() {
		var a model.Article
		if err := rows.Scan(&a.ID, &a.AuthorID, &a.AuthorName, &a.Title, &a.Body, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan article row: %w", err)
		}
		a.CreatedAt = a.CreatedAt.UTC()
		articles = append(articles, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate article rows: %w", err)
	}

	return articles, nil
}

func buildListQuery(params ListParams) (string, []any) {
	var sb strings.Builder
	args := make([]any, 0, 6)

	if params.AuthorID != "" {
		// Avoid joining authors on every row because author_id & author_name were resolved in step 1.
		sb.WriteString(`SELECT a.id, a.author_id, ? AS author_name, a.title, a.body, a.created_at FROM articles_kd7 a`)
		args = append(args, params.AuthorName)
	} else {
		sb.WriteString(`SELECT a.id, a.author_id, au.name AS author_name, a.title, a.body, a.created_at FROM articles_kd7 a INNER JOIN authors au ON au.id = a.author_id`)
	}

	conditions := make([]string, 0, 3)
	if params.AuthorID != "" {
		conditions = append(conditions, `a.author_id = ?`)
		args = append(args, params.AuthorID)
	}
	if params.Query != "" {
		conditions = append(conditions, `MATCH(a.title, a.body) AGAINST (? IN NATURAL LANGUAGE MODE)`)
		args = append(args, params.Query)
	}
	if params.Cursor != nil {
		cursorTime := params.Cursor.CreatedAt()
		// Using <= + tie-breaker enables MySQL range scan on the leading created_at column.
		conditions = append(conditions, `a.created_at <= ? AND (a.created_at < ? OR a.id < ?)`)
		args = append(args, cursorTime, cursorTime, params.Cursor.ID)
	}

	if len(conditions) > 0 {
		sb.WriteString(` WHERE `)
		sb.WriteString(strings.Join(conditions, ` AND `))
	}

	sb.WriteString(` ORDER BY a.created_at DESC, a.id DESC LIMIT ?`)
	args = append(args, params.Limit)

	return sb.String(), args
}

func mapMySQLError(err error, action string) error {
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case mysqlErrDupEntry:
			return ErrDuplicateArticleID
		case mysqlErrNoReferencedFK:
			return ErrAuthorNotFound
		}
	}
	return fmt.Errorf("%s: %w", action, err)
}
