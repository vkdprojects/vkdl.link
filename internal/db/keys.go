package db

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// APIKey é uma chave de API. O segredo em si nunca é guardado, só o hash.
type APIKey struct {
	ID            string
	Name          string
	KeyHash       string
	RetentionDays int // 0 = para sempre
	CreatedAt     time.Time
	RevokedAt     *time.Time
	Sponsor       bool  // apoiador: arquivos guardados para sempre, até QuotaBytes
	QuotaBytes    int64 // soma máxima dos arquivos da chave; 0 = sem limite
}

// Active diz se a chave ainda pode ser usada.
func (k APIKey) Active() bool { return k.RevokedAt == nil }

const keyCols = `id, name, key_hash, retention_days, created_at, revoked_at, sponsor, quota_bytes`

func scanKey(row interface{ Scan(...any) error }) (APIKey, error) {
	var k APIKey
	var revoked sql.NullTime
	err := row.Scan(&k.ID, &k.Name, &k.KeyHash, &k.RetentionDays, &k.CreatedAt, &revoked, &k.Sponsor, &k.QuotaBytes)
	if errors.Is(err, sql.ErrNoRows) {
		return k, ErrNotFound
	}
	k.CreatedAt, k.RevokedAt = utc(k.CreatedAt), timePtr(revoked)
	return k, err
}

// CreateKey grava uma nova chave; ErrConflict se id ou hash repetirem.
func (d *DB) CreateKey(ctx context.Context, k APIKey) error {
	_, err := d.sql.ExecContext(ctx, `INSERT INTO api_keys (`+keyCols+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		k.ID, k.Name, k.KeyHash, k.RetentionDays, k.CreatedAt, nullTime(k.RevokedAt), k.Sponsor, k.QuotaBytes)
	if isConstraint(err) {
		return ErrConflict
	}
	return err
}

// KeyByHash busca uma chave pelo hash do segredo (inclui revogadas).
func (d *DB) KeyByHash(ctx context.Context, hash string) (APIKey, error) {
	return scanKey(d.sql.QueryRowContext(ctx, `SELECT `+keyCols+` FROM api_keys WHERE key_hash = $1`, hash))
}

// ListKeys devolve todas as chaves, das mais novas para as mais antigas.
func (d *DB) ListKeys(ctx context.Context) ([]APIKey, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT `+keyCols+` FROM api_keys ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIKey{}
	for rows.Next() {
		k, err := scanKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// RevokeKey marca a chave como revogada (idempotente); ErrNotFound se não existir.
func (d *DB) RevokeKey(ctx context.Context, id string, now time.Time) error {
	res, err := d.sql.ExecContext(ctx, `UPDATE api_keys SET revoked_at = COALESCE(revoked_at, $1) WHERE id = $2`, now, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// KeyBytes devolve a soma dos tamanhos dos arquivos enviados com a chave id.
func (d *DB) KeyBytes(ctx context.Context, id string) (int64, error) {
	var n int64
	err := d.sql.QueryRowContext(ctx, `SELECT COALESCE(SUM(size), 0)::bigint FROM files WHERE api_key_id = $1`, id).Scan(&n)
	return n, err
}

// KeysUsage devolve, por id de chave, quantos bytes de arquivos ela ocupa
// (chaves sem arquivos não aparecem).
func (d *DB) KeysUsage(ctx context.Context) (map[string]int64, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT api_key_id, SUM(size)::bigint FROM files WHERE api_key_id IS NOT NULL GROUP BY api_key_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var n int64
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}
