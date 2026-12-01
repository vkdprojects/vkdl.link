package db

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"time"

	_ "modernc.org/sqlite" // só para ler o banco antigo (CGO_ENABLED=0)
)

// ImportResult conta o que ImportSQLite copiou.
type ImportResult struct {
	Keys, Files       int // linhas lidas do SQLite
	NewKeys, NewFiles int // linhas que não existiam e foram inseridas
}

// ImportSQLite copia chaves e arquivos de um banco SQLite das versões
// anteriores do vkdl (aberto só para leitura). Linhas cujo id já existe são
// mantidas como estão, então rodar de novo é seguro: só entra o que faltar
// (ex.: envios que a instância antiga gravou durante o deploy). Tudo numa
// transação: ou entra tudo, ou nada.
func (d *DB) ImportSQLite(ctx context.Context, path string) (ImportResult, error) {
	var r ImportResult
	q := url.Values{}
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout(10000)")
	src, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return r, err
	}
	defer src.Close()

	// o banco v1 não tem sponsor/quota_bytes
	extra := "0, 0"
	if ok, err := sqliteHasColumn(ctx, src, "api_keys", "quota_bytes"); err != nil {
		return r, fmt.Errorf("lendo o SQLite: %w", err)
	} else if ok {
		extra = "sponsor, quota_bytes"
	}

	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return r, err
	}
	defer tx.Rollback()

	rows, err := src.QueryContext(ctx, `SELECT id, name, key_hash, retention_days, created_at, revoked_at, `+extra+` FROM api_keys`)
	if err != nil {
		return r, fmt.Errorf("lendo chaves do SQLite: %w", err)
	}
	for rows.Next() {
		var k APIKey
		var created int64
		var revoked sql.NullInt64
		if err := rows.Scan(&k.ID, &k.Name, &k.KeyHash, &k.RetentionDays, &created, &revoked, &k.Sponsor, &k.QuotaBytes); err != nil {
			rows.Close()
			return r, err
		}
		r.Keys++
		res, err := tx.ExecContext(ctx, `INSERT INTO api_keys (`+keyCols+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING`,
			k.ID, k.Name, k.KeyHash, k.RetentionDays, ms(created), nullTime(msPtr(revoked)), k.Sponsor, k.QuotaBytes)
		if err != nil {
			rows.Close()
			return r, fmt.Errorf("chave %s: %w", k.ID, err)
		}
		n, _ := res.RowsAffected()
		r.NewKeys += int(n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return r, err
	}

	rows, err = src.QueryContext(ctx, `SELECT `+fileCols+` FROM files`)
	if err != nil {
		return r, fmt.Errorf("lendo arquivos do SQLite: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var f File
		var keyID, ipHash sql.NullString
		var created int64
		var expires sql.NullInt64
		if err := rows.Scan(&f.ID, &f.Ext, &f.MIME, &f.Size, &f.SHA256, &f.DeleteTokenHash, &keyID, &ipHash, &created, &expires); err != nil {
			return r, err
		}
		r.Files++
		res, err := tx.ExecContext(ctx, `INSERT INTO files (`+fileCols+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) ON CONFLICT DO NOTHING`,
			f.ID, f.Ext, f.MIME, f.Size, f.SHA256, f.DeleteTokenHash, nullString(keyID.String), nullString(ipHash.String),
			ms(created), nullTime(msPtr(expires)))
		if err != nil {
			return r, fmt.Errorf("arquivo %s: %w", f.ID, err)
		}
		n, _ := res.RowsAffected()
		r.NewFiles += int(n)
	}
	if err := rows.Err(); err != nil {
		return r, err
	}
	return r, tx.Commit()
}

func sqliteHasColumn(ctx context.Context, conn *sql.DB, table, col string) (bool, error) {
	var n int
	err := conn.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info(?) WHERE name = ?`, table, col).Scan(&n)
	return n > 0, err
}

func ms(v int64) time.Time { return time.UnixMilli(v).UTC() }

func msPtr(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := ms(v.Int64)
	return &t
}
