// Package db guarda os metadados (arquivos e chaves de API) no PostgreSQL.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // driver "pgx" para database/sql
)

// ErrNotFound indica que a linha procurada não existe.
var ErrNotFound = errors.New("db: não encontrado")

// ErrConflict indica violação de unicidade (ex.: id de arquivo repetido).
var ErrConflict = errors.New("db: conflito de chave")

// DB envolve o pool de conexões com o PostgreSQL.
type DB struct {
	sql *sql.DB
}

// migrations leva o schema da versão i para a i+1 (a posição é a versão).
// Nunca altere uma migração já publicada: acrescente outra no fim.
var migrations = []string{
	// 1: schema inicial (veio do SQLite, com apoiadores e cota por chave)
	`CREATE TABLE api_keys (
		id             TEXT PRIMARY KEY,
		name           TEXT NOT NULL,
		key_hash       TEXT NOT NULL UNIQUE,
		retention_days INTEGER NOT NULL DEFAULT 0,
		sponsor        BOOLEAN NOT NULL DEFAULT false,
		quota_bytes    BIGINT NOT NULL DEFAULT 0,
		created_at     TIMESTAMPTZ NOT NULL,
		revoked_at     TIMESTAMPTZ
	);
	CREATE TABLE files (
		id                TEXT PRIMARY KEY,
		ext               TEXT NOT NULL,
		mime              TEXT NOT NULL,
		size              BIGINT NOT NULL,
		sha256            TEXT NOT NULL,
		delete_token_hash TEXT NOT NULL,
		api_key_id        TEXT REFERENCES api_keys(id),
		ip_hash           TEXT,
		created_at        TIMESTAMPTZ NOT NULL,
		expires_at        TIMESTAMPTZ
	);
	CREATE INDEX files_created_at ON files(created_at, id);
	CREATE INDEX files_api_key_id ON files(api_key_id);`,
}

// migrationLock é a chave do pg_advisory_xact_lock que serializa migrações
// (no deploy sem parada, a instância nova e a velha podem subir juntas).
const migrationLock = 0x766b646c // "vkdl"

// Open conecta em url (postgres://usuario:senha@host:5432/banco?sslmode=...)
// e aplica as migrações pendentes. A url nunca aparece nos erros.
func Open(ctx context.Context, url string) (*DB, error) {
	conn, err := sql.Open("pgx", url)
	if err != nil {
		return nil, errors.New("VKDL_DATABASE_URL inválida")
	}
	conn.SetMaxOpenConns(10)
	conn.SetMaxIdleConns(5)
	conn.SetConnMaxIdleTime(5 * time.Minute)
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := conn.PingContext(pctx); err != nil {
		conn.Close()
		return nil, fmt.Errorf("conectando ao PostgreSQL: %w", redact(err))
	}
	d := &DB{sql: conn}
	if err := d.migrate(ctx); err != nil {
		conn.Close()
		return nil, fmt.Errorf("migrando schema: %w", err)
	}
	return d, nil
}

func (d *DB) migrate(ctx context.Context) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, migrationLock); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_version (version INTEGER NOT NULL)`); err != nil {
		return err
	}
	var v int
	err = tx.QueryRowContext(ctx, `SELECT version FROM schema_version`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_version (version) VALUES (0)`); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if v > len(migrations) {
		return fmt.Errorf("o banco está na versão %d, mais nova que este binário (%d)", v, len(migrations))
	}
	for i := v; i < len(migrations); i++ {
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			return fmt.Errorf("migração %d: %w", i+1, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE schema_version SET version = $1`, len(migrations)); err != nil {
		return err
	}
	return tx.Commit()
}

// redact tira do erro de conexão qualquer coisa além da mensagem do servidor
// ou da rede (o pgconn pode citar host e usuário, nunca a senha; mesmo assim
// preferimos não repetir a configuração nos logs).
func redact(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return fmt.Errorf("%s (%s)", pe.Message, pe.Code)
	}
	var ce *pgconn.ConnectError
	if errors.As(err, &ce) {
		return errors.New("servidor inacessível ou credenciais recusadas (confira VKDL_DATABASE_URL)")
	}
	return err
}

// Close fecha o pool.
func (d *DB) Close() error { return d.sql.Close() }

// Ping verifica se o banco responde (usado pelo /healthz).
func (d *DB) Ping(ctx context.Context) error {
	return d.sql.PingContext(ctx)
}

// isConstraint diz se err é violação de restrição (classe 23: unicidade,
// chave estrangeira...).
func isConstraint(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && len(pe.Code) == 5 && pe.Code[:2] == "23"
}

// utc normaliza tempos lidos do banco (timestamptz volta no fuso local).
func utc(t time.Time) time.Time { return t.UTC() }

func nullTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return *t
}

func timePtr(n sql.NullTime) *time.Time {
	if !n.Valid {
		return nil
	}
	t := n.Time.UTC()
	return &t
}
