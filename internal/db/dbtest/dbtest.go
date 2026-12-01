// Package dbtest abre bancos de teste isolados no PostgreSQL apontado por
// VKDL_TEST_DATABASE_URL: cada teste ganha um schema próprio, apagado no fim.
// Sem a variável, os testes que precisam de banco são pulados.
package dbtest

import (
	"context"
	"testing"

	"github.com/vkdprojects/vkdl.link/internal/db"
	"github.com/vkdprojects/vkdl.link/internal/db/dbschema"
)

// Open devolve um *db.DB num schema novo e vazio.
func Open(t testing.TB) *db.DB {
	t.Helper()
	url := dbschema.URL(t)
	d, err := db.Open(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}
