// Package dbschema cria schemas descartáveis para testes no PostgreSQL de
// VKDL_TEST_DATABASE_URL. Fica separado de dbtest para os testes do próprio
// pacote db poderem usá-lo sem ciclo de importação.
package dbschema

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// Env é a variável com a URL do PostgreSQL de teste.
const Env = "VKDL_TEST_DATABASE_URL"

// URL cria um schema novo, agenda sua remoção e devolve a URL de teste com
// search_path apontando para ele. Pula o teste se Env não estiver definida.
func URL(t testing.TB) string {
	t.Helper()
	base := os.Getenv(Env)
	if base == "" {
		t.Skip(Env + " não definida; pulando teste que precisa de PostgreSQL")
	}
	b := make([]byte, 6)
	rand.Read(b)
	schema := "t_" + hex.EncodeToString(b)

	admin, err := sql.Open("pgx", base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.ExecContext(context.Background(), `CREATE SCHEMA `+schema); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		admin.ExecContext(context.Background(), `DROP SCHEMA `+schema+` CASCADE`)
		admin.Close()
	})

	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}
