CREATE TABLE IF NOT EXISTS authors (
    id VARCHAR(64) NOT NULL,
    name VARCHAR(255) NOT NULL,
    PRIMARY KEY (id),
    INDEX idx_authors_name (name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS articles_kd7 (
    id VARCHAR(64) NOT NULL,
    author_id VARCHAR(64) NOT NULL,
    title VARCHAR(500) NOT NULL,
    body MEDIUMTEXT NOT NULL,
    created_at DATETIME(6) NOT NULL,
    PRIMARY KEY (id),
    CONSTRAINT fk_articles_kd7_author FOREIGN KEY (author_id) REFERENCES authors (id)
        ON DELETE RESTRICT ON UPDATE CASCADE,
    INDEX idx_articles_kd7_author_created (author_id, created_at DESC, id DESC),
    INDEX idx_articles_kd7_created_id (created_at DESC, id DESC),
    FULLTEXT INDEX ftx_articles_kd7_title_body (title, body)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
