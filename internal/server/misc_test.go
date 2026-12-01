package server

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"strings"
	"testing"

	"github.com/vkdprojects/vkdl.link/internal/janitor"
)

func TestHealthz(t *testing.T) {
	e := newEnv(t)
	resp := e.do("GET", "/healthz", nil, nil)
	expectStatus(t, resp, http.StatusOK)
	if m := decodeJSON(t, resp.Body); m["status"] != "ok" {
		t.Fatalf("healthz = %v", m)
	}
	e.db.Close()
	expectStatus(t, e.do("GET", "/healthz", nil, nil), http.StatusServiceUnavailable)
}

func TestIndexPage(t *testing.T) {
	e := newEnv(t)
	resp := e.do("GET", "/", nil, nil)
	expectStatus(t, resp, http.StatusOK)
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("Content-Type = %q", resp.Header.Get("Content-Type"))
	}
	body := readAll(t, resp.Body)
	page := string(body)
	for _, s := range []string{
		`<html lang="pt-BR">`, "Compartilhe imagens com",
		"https://vkdl.test/v1/upload", "AGPL-3.0", "https://github.com/vkdprojects/vkdl.link",
		"https://github.com/FabioHAraujo/Recortei", "prefers-color-scheme",
		"não têm prazo garantido", "mais antigas são apagadas primeiro",
		"Não guardamos o seu IP", "Para devs", "Para IAs", "X-Delete-Token", `type="file"`,
		`role="tablist"`, `id="ai-snippet"`, "# Sharing images with vkdl.link",
		`<link rel="canonical" href="https://vkdl.test/">`,
		`<link rel="alternate" hreflang="x-default" href="https://vkdl.test/">`,
	} {
		if !strings.Contains(page, s) {
			t.Errorf("página sem %q", s)
		}
	}
	// "/" é só pt-BR: os outros idiomas ficam nos seus caminhos
	if strings.Contains(page, "Share images with") {
		t.Error("página em pt-BR com texto em inglês")
	}
	// o limite vem da configuração (1 MB no ambiente de teste), legível e em bytes para o script
	if !strings.Contains(page, "até 1 MB") || !strings.Contains(page, `data-max-bytes="1048576"`) || !strings.Contains(page, "up to 1 MB. The type") {
		t.Error("página sem o tamanho máximo da configuração")
	}
	// autocontida: nada carregado de fora e nada de HTML montado com dados
	for _, s := range []string{"<script src", "<link rel=\"stylesheet\"", "@import", "url(http", "innerHTML", "eval(", "new Function"} {
		if strings.Contains(page, s) {
			t.Errorf("página contém %q", s)
		}
	}
	// só "/" redireciona para o idioma salvo; as outras páginas não têm esse script
	if !strings.Contains(page, `localStorage.getItem("vkdl-lang")]`) {
		t.Error("\"/\" sem o redirecionamento para o idioma escolhido")
	}

	csp := resp.Header.Get("Content-Security-Policy")
	checkPageCSP(t, "/", body, csp)

	head := e.do("HEAD", "/", nil, nil)
	expectStatus(t, head, http.StatusOK)
	if head.Header.Get("Content-Security-Policy") != csp {
		t.Error("HEAD com CSP diferente do GET")
	}
}

// checkPageCSP confere a CSP de uma página: só os blocos inline dela, pelo hash, sem 'unsafe-inline'.
func checkPageCSP(t *testing.T, path string, body []byte, csp string) {
	t.Helper()
	for _, s := range []string{"default-src 'none'", "connect-src 'self'", "frame-ancestors 'none'", "base-uri 'none'"} {
		if !strings.Contains(csp, s) {
			t.Errorf("%s: CSP sem %q: %s", path, s, csp)
		}
	}
	if strings.Contains(csp, "unsafe-") {
		t.Errorf("%s: CSP afrouxada: %s", path, csp)
	}
	for _, tag := range []string{"script", "style"} {
		blocks := regexp.MustCompile(`(?s)<`+tag+`>(.*?)</`+tag+`>`).FindAllSubmatch(body, -1)
		if len(blocks) == 0 {
			t.Fatalf("%s: página sem <%s>", path, tag)
		}
		var want []string
		for _, b := range blocks {
			sum := sha256.Sum256(b[1])
			want = append(want, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
		}
		if d := tag + "-src " + strings.Join(want, " ") + ";"; !strings.Contains(csp, d) {
			t.Errorf("%s: CSP sem %q: %s", path, d, csp)
		}
	}
	// todo bloco com atributos ficaria fora da política
	if regexp.MustCompile(`<(script|style)\s`).Match(body) {
		t.Errorf("%s: <script>/<style> com atributos não entram no hash da CSP", path)
	}
	if regexp.MustCompile(`\son[a-z]+=|\sstyle=`).Match(body) {
		t.Errorf("%s: atributos on*/style= são bloqueados pela CSP", path)
	}
}

func TestIndexPageLocales(t *testing.T) {
	e := newEnv(t)
	want := map[string][2]string{ // caminho → {lang, um texto da página}
		"/en": {"en", "Share images with <em>a link</em>."},
		"/es": {"es", "Comparte imágenes con <em>un enlace</em>."},
		"/fr": {"fr", "Partagez des images avec <em>un lien</em>."},
		"/de": {"de", "Bilder teilen mit <em>einem Link</em>."},
		"/zh": {"zh-CN", "用<em>一个链接</em>分享图片。"},
	}
	if len(want)+1 != len(locales) {
		t.Fatalf("%d idiomas, o teste conhece %d", len(locales), len(want)+1)
	}
	for path, w := range want {
		resp := e.do("GET", path, nil, nil)
		expectStatus(t, resp, http.StatusOK)
		body := readAll(t, resp.Body)
		page := string(body)
		for _, s := range []string{
			`<html lang="` + w[0] + `">`, w[1],
			`<link rel="canonical" href="https://vkdl.test` + path + `">`,
			`hreflang="pt-BR" href="https://vkdl.test/"`,
			`aria-current="page">`, "https://vkdl.test/v1/upload", `id="ai-snippet"`,
		} {
			if !strings.Contains(page, s) {
				t.Errorf("%s sem %q", path, s)
			}
		}
		if strings.Contains(page, "Compartilhe imagens") {
			t.Errorf("%s com texto em pt-BR", path)
		}
		if strings.Contains(page, `localStorage.getItem("vkdl-lang")]`) {
			t.Errorf("%s não devia redirecionar pelo idioma salvo", path)
		}
		checkPageCSP(t, path, body, resp.Header.Get("Content-Security-Policy"))
	}
	// caminhos de idioma não engolem ids de arquivo nem viram outra coisa
	expectStatus(t, e.do("GET", "/en/", nil, nil), http.StatusNotFound)
	expectStatus(t, e.do("GET", "/it", nil, nil), http.StatusNotFound)
}

// Todo idioma tem exatamente as chaves do pt-BR, nada vazio, e os mesmos marcadores.
func TestLocalesComplete(t *testing.T) {
	var base *locale
	for _, l := range locales {
		if l.Code == "pt" {
			base = l
		}
	}
	if base == nil || locales[0] != base || base.Meta.Path != "/" {
		t.Fatal("pt-BR devia ser o primeiro idioma, em \"/\"")
	}
	flat := func(l *locale) map[string]string {
		m := map[string]string{}
		for k, v := range l.Page {
			m["page."+k] = v
		}
		var walk func(prefix string, v any)
		walk = func(prefix string, v any) {
			switch x := v.(type) {
			case map[string]any:
				for k, vv := range x {
					walk(prefix+"."+k, vv)
				}
			case string:
				m[prefix] = x
			default:
				t.Errorf("%s: %s não é texto", l.Code, prefix)
			}
		}
		walk("js", l.JS)
		return m
	}
	marks := regexp.MustCompile(`\{\w+\}|<[a-z]+`)
	want := flat(base)
	paths := map[string]bool{}
	for _, l := range locales {
		if l.Meta.Tag == "" || l.Meta.Name == "" || l.Meta.Suggest == "" || !strings.HasPrefix(l.Meta.Path, "/") || paths[l.Meta.Path] {
			t.Errorf("%s: meta incompleta ou caminho repetido: %+v", l.Code, l.Meta)
		}
		paths[l.Meta.Path] = true
		got := flat(l)
		for k, v := range want {
			g, ok := got[k]
			if !ok || strings.TrimSpace(g) == "" {
				t.Errorf("%s: falta %s", l.Code, k)
				continue
			}
			if a, b := strings.Join(marks.FindAllString(v, -1), " "), strings.Join(marks.FindAllString(g, -1), " "); a != b {
				t.Errorf("%s: %s com marcadores %q, pt-BR tem %q", l.Code, k, b, a)
			}
		}
		for k := range got {
			if _, ok := want[k]; !ok {
				t.Errorf("%s: chave sobrando %s", l.Code, k)
			}
		}
	}
}

func TestIndexPageMaxUploadFromConfig(t *testing.T) {
	e := newEnv(t, func(o *Options, _ *janitor.Janitor) { o.MaxUpload = 20 << 20 })
	page := string(readAll(t, e.do("GET", "/", nil, nil).Body))
	for _, s := range []string{"até 20 MB", `data-max-bytes="20971520"`} {
		if !strings.Contains(page, s) {
			t.Errorf("página sem %q", s)
		}
	}
	if page := string(readAll(t, e.do("GET", "/en", nil, nil).Body)); !strings.Contains(page, "up to 20 MB") {
		t.Error("/en sem o tamanho máximo da configuração")
	}
}

// Regras de entrada do script da página (o comportamento em si é conferido no navegador):
// o <input type="file"> é limpo a cada escolha, para que repetir o mesmo arquivo depois de
// um erro dispare "change" de novo, e colar/soltar só vale no estado inicial, para que um
// segundo envio não substitua o resultado (e o único link de remoção) sem aviso.
func TestPageScriptInputRules(t *testing.T) {
	change := regexp.MustCompile(`(?s)input\.addEventListener\("change", \(\) => \{(.*?)\n  \}\);`).FindStringSubmatch(pageHTML)
	if change == nil {
		t.Fatal("página sem o tratador de change do input")
	}
	clear, call := strings.Index(change[1], `input.value = "";`), strings.Index(change[1], "upload(")
	if clear < 0 || call < 0 || clear > call {
		t.Errorf("o input devia ser limpo antes do envio: %s", change[1])
	}
	if !strings.Contains(pageHTML, "const canTakeFile = () => !busy && !drop.hidden;") {
		t.Error("colar/soltar devia valer só com o quadro inicial (#drop) visível")
	}
	for _, s := range []string{"canTakeFile()) upload(e.dataTransfer.files[0])", "if (!canTakeFile() || !e.clipboardData) return;"} {
		if !strings.Contains(pageHTML, s) {
			t.Errorf("soltar/colar sem passar por canTakeFile: falta %q", s)
		}
	}
}

func TestInlineHashes(t *testing.T) {
	sum := sha256.Sum256([]byte("a()"))
	h := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	if got := inlineHashes([]byte("x<script>a()</script>y<script>a()</script>"), "script"); len(got) != 2 || got[0] != h || got[1] != h {
		t.Errorf("inlineHashes = %v", got)
	}
	if got := inlineHashes([]byte("<p>nada</p>"), "style"); len(got) != 1 || got[0] != "'none'" {
		t.Errorf("sem blocos = %v", got)
	}
}

func TestUnknownRoutesAreJSON404(t *testing.T) {
	e := newEnv(t)
	for _, rt := range [][2]string{{"GET", "/v1/upload"}, {"GET", "/v1/nada"}, {"POST", "/qualquer/coisa"}, {"PUT", "/aaaaaaaa.png"}, {"GET", "/a/b"}} {
		resp := e.do(rt[0], rt[1], nil, nil)
		expectStatus(t, resp, http.StatusNotFound)
		if m := decodeJSON(t, resp.Body); m["error"] != "not_found" || m["message"] == "" {
			t.Errorf("%s %s: corpo = %v", rt[0], rt[1], m)
		}
	}
}

func TestClientIP(t *testing.T) {
	cf := []netip.Prefix{netip.MustParsePrefix("173.245.48.0/20"), netip.MustParsePrefix("2606:4700::/32")}
	cases := []struct {
		name    string
		headers map[string]string
		remote  string
		want    string
	}{
		// Produção: Cloudflare -> Traefik (rede privada) -> nós. Traefik acrescenta a borda no fim do XFF.
		{"via cloudflare e traefik", map[string]string{"CF-Connecting-IP": "203.0.113.5", "X-Forwarded-For": "203.0.113.5, 173.245.48.10"}, "10.0.0.1:1234", "203.0.113.5"},
		{"cloudflare em ipv6", map[string]string{"CF-Connecting-IP": "2001:db8::7", "X-Forwarded-For": "2606:4700::1"}, "172.18.0.5:80", "2001:db8::7"},
		// Ataque: fala direto com a origem e forja os cabeçalhos. A borda real (último XFF) vence.
		{"cabeçalho forjado direto na origem", map[string]string{"CF-Connecting-IP": "203.0.113.5", "X-Forwarded-For": "173.245.48.10, 198.51.100.66"}, "10.0.0.1:1234", "198.51.100.66"},
		{"forja sem xff", map[string]string{"CF-Connecting-IP": "203.0.113.5"}, "198.51.100.66:4444", "198.51.100.66"},
		{"cabeçalho inválido vindo da cloudflare", map[string]string{"CF-Connecting-IP": "lixo", "X-Forwarded-For": "173.245.48.10"}, "10.0.0.1:1234", "173.245.48.10"},
		{"conexão pública direta", nil, "192.0.2.4:5555", "192.0.2.4"},
		{"ipv6 direto", nil, "[2001:db8::2]:443", "2001:db8::2"},
		{"proxy interno sem xff", nil, "10.0.0.1:1234", "10.0.0.1"},
		{"remote inválido", nil, "nonsense", "unknown"},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		for k, v := range c.headers {
			r.Header.Set(k, v)
		}
		if got := clientIP(r, "CF-Connecting-IP", cf); got != c.want {
			t.Errorf("%s: clientIP = %q, quero %q", c.name, got, c.want)
		}
	}
	// Sem faixas confiáveis, o cabeçalho nunca é usado.
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "173.245.48.10:1"
	r.Header.Set("CF-Connecting-IP", "203.0.113.5")
	if got := clientIP(r, "CF-Connecting-IP", nil); got != "173.245.48.10" {
		t.Errorf("sem faixas confiáveis: %q", got)
	}
}

func TestRecoverReturnsJSON500(t *testing.T) {
	e := newEnv(t)
	s := &Server{log: e.jan.Log}
	h := s.withRecover(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), `"internal"`) {
		t.Fatalf("recover = %d %s", rec.Code, rec.Body)
	}
}

func TestHumanBytes(t *testing.T) {
	for in, want := range map[int64]string{20 << 20: "20 MB", 1 << 30: "1 GB", 4096: "4 KB", 1000: "1000 bytes"} {
		if got := humanBytes(in); got != want {
			t.Errorf("humanBytes(%d) = %q, quero %q", in, got, want)
		}
	}
}
