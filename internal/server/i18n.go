package server

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"strings"
)

// Textos da página inicial, um arquivo por idioma em locales/. Cada idioma é
// servido no seu próprio caminho ("/" é o pt-BR), já renderizado no servidor:
// funciona sem JavaScript, não pisca no idioma errado e pode ir para cache.

//go:embed locales/*.json
var localeFS embed.FS

// localeOrder é a ordem do menu de idiomas; o primeiro é o padrão, em "/".
var localeOrder = []string{"pt", "en", "es", "fr", "de", "zh"}

type localeMeta struct {
	Tag     string `json:"tag"`     // atributo lang e hreflang (BCP 47)
	Path    string `json:"path"`    // onde a página deste idioma é servida
	Name    string `json:"name"`    // nome do idioma nele mesmo, para o menu
	Suggest string `json:"suggest"` // convite para ler a página neste idioma
}

type locale struct {
	Code string            `json:"-"`
	Meta localeMeta        `json:"meta"`
	Page map[string]string `json:"page"` // textos do HTML (podem ter marcação; são nossos, não do usuário)
	JS   map[string]any    `json:"js"`   // textos usados pelo script; chaves também valem em T
}

var locales = mustLoadLocales()

func mustLoadLocales() []*locale {
	out := make([]*locale, 0, len(localeOrder))
	for _, code := range localeOrder {
		b, err := localeFS.ReadFile("locales/" + code + ".json")
		if err != nil {
			panic(err)
		}
		l := &locale{Code: code}
		if err := json.Unmarshal(b, l); err != nil {
			panic(fmt.Sprintf("locales/%s.json: %v", code, err))
		}
		out = append(out, l)
	}
	return out
}

// localePaths mapeia código → caminho, para o script e o menu.
func localePaths() map[string]string {
	m := make(map[string]string, len(locales))
	for _, l := range locales {
		m[l.Code] = l.Meta.Path
	}
	return m
}

// pageData é o que o template recebe ao renderizar a página de um idioma.
type pageData struct {
	BaseURL   string
	MaxUpload string
	MaxBytes  int64
	Loc       *locale
	Locales   []*locale
	Paths     map[string]string
	Suggest   map[string]map[string]string // código → {text, tag, path}
}

func (d pageData) lookup(key string) string {
	if s, ok := d.Loc.Page[key]; ok {
		return s
	}
	if s, ok := d.Loc.JS[key].(string); ok {
		return s
	}
	panic(fmt.Sprintf("locales/%s.json: falta a chave %q", d.Loc.Code, key))
}

func (d pageData) fill(s string, esc func(string) string) string {
	return strings.NewReplacer("{max}", esc(d.MaxUpload), "{base}", esc(d.BaseURL)).Replace(s)
}

// T devolve o texto como HTML (para o corpo da página). Os textos vêm dos
// arquivos de idioma do próprio projeto; só {max} e {base} são escapados.
func (d pageData) T(key string) template.HTML {
	return template.HTML(d.fill(d.lookup(key), template.HTMLEscapeString))
}

// S devolve o texto puro, para atributos e <title> (o template escapa).
func (d pageData) S(key string) string {
	return d.fill(d.lookup(key), func(s string) string { return s })
}
