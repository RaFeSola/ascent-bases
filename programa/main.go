package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed index.html
var webFS embed.FS

const porta = "127.0.0.1:47811"
const tamParte = 8 << 20

// ---------- configuração ----------

type Config struct {
	Servidor string `json:"servidor"`
	Pasta    string `json:"pasta"`
}

// ---------- sessão (login) ----------

type Usuario struct {
	Login  string `json:"login"`
	Nome   string `json:"nome"`
	Admin  bool   `json:"admin"`
	Trocar bool   `json:"trocar"`
}

var (
	sesMu sync.Mutex
	token string
)

func arqSessao() string { return filepath.Join(pastaDados(), "sessao.json") }

func carregarSessao() {
	var s struct{ Token string }
	if b, err := os.ReadFile(arqSessao()); err == nil && json.Unmarshal(b, &s) == nil {
		token = s.Token
	}
}

func definirToken(t string) {
	sesMu.Lock()
	token = t
	sesMu.Unlock()
	b, _ := json.Marshal(map[string]string{"token": t})
	os.WriteFile(arqSessao(), b, 0600)
}

func tokenAtual() string { sesMu.Lock(); defer sesMu.Unlock(); return token }

var euAtual Usuario // atualizado a cada consulta da tela

func eu() Usuario { sesMu.Lock(); defer sesMu.Unlock(); return euAtual }

var cfg Config

const servidorPadrao = "https://srv2288703.hstgr.cloud/ascent"

func carregarConfig() error {
	exe, _ := os.Executable()
	if b, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "config.json")); err == nil {
		if err := json.Unmarshal(b, &cfg); err != nil {
			return fmt.Errorf("config.json inválido: %v", err)
		}
	}
	if cfg.Servidor == "" {
		cfg.Servidor = servidorPadrao
	}
	cfg.Servidor = strings.TrimRight(cfg.Servidor, "/")
	if cfg.Pasta == "" {
		cfg.Pasta = filepath.Join(pastaDocumentos(), "BASES")
	}
	return os.MkdirAll(cfg.Pasta, 0755)
}

// ---------- estado local (bases retiradas por este PC) ----------

type Retirada struct {
	Versao   int    `json:"versao"`
	SHA256   string `json:"sha256"`
	Tamanho  int64  `json:"tamanho"`
	ModTime  int64  `json:"modtime"`
	Retirada string `json:"retirada"`
	Login    string `json:"login"`
	Nome     string `json:"nome"`
}

var (
	estMu  sync.Mutex
	estado = map[string]*Retirada{} // chave: nome em minúsculas
)

func arqEstado() string { return filepath.Join(pastaDados(), "retiradas.json") }

func carregarEstado() {
	b, err := os.ReadFile(arqEstado())
	if err == nil {
		json.Unmarshal(b, &estado)
	}
}

func salvarEstado() {
	os.MkdirAll(pastaDados(), 0755)
	b, _ := json.MarshalIndent(estado, "", " ")
	tmp := arqEstado() + ".tmp"
	if os.WriteFile(tmp, b, 0644) == nil {
		os.Rename(tmp, arqEstado())
	}
}

// ---------- cliente da API da VPS ----------

type BaseVPS struct {
	Nome       string     `json:"nome"`
	Versao     int        `json:"versao"`
	SHA256     string     `json:"sha256"`
	Tamanho    int64      `json:"tamanho"`
	Atualizado string     `json:"atualizado"`
	Por        string     `json:"por"`
	Com        []Detentor `json:"com"`
}

type Detentor struct {
	Tecnico string `json:"tecnico"`
	Desde   string `json:"desde"`
}

var httpc = &http.Client{}

func api(method, caminho string, body io.Reader, out any) (*http.Response, error) {
	req, _ := http.NewRequest(method, cfg.Servidor+caminho, body)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		if _, bin := body.(*bytes.Reader); bin {
			req.Header.Set("Content-Type", "application/octet-stream")
		}
	}
	req.Header.Set("Authorization", "Bearer "+tokenAtual())
	resp, err := httpc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("sem conexão com a VPS (%v)", err)
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		var e struct {
			Detail any `json:"detail"`
		}
		raw, _ := io.ReadAll(resp.Body)
		json.Unmarshal(raw, &e)
		msg := fmt.Sprint(e.Detail)
		if e.Detail == nil {
			msg = strings.TrimSpace(string(raw))
		}
		return resp, &ErroAPI{resp.StatusCode, msg}
	}
	if out != nil {
		defer resp.Body.Close()
		return resp, json.NewDecoder(resp.Body).Decode(out)
	}
	return resp, nil
}

type ErroAPI struct {
	Status int
	Msg    string
}

func (e *ErroAPI) Error() string { return e.Msg }

func listarVPS() ([]BaseVPS, error) {
	var l []BaseVPS
	_, err := api("GET", "/api/bases", nil, &l)
	return l, err
}

// ---------- tarefas em andamento (baixar / devolver / enviar) ----------

type Tarefa struct {
	ID     int    `json:"id"`
	Tipo   string `json:"tipo"`
	Base   string `json:"base"`
	Etapa  string `json:"etapa"`
	Feito  int64  `json:"feito"`
	Total  int64  `json:"total"`
	Fim    bool   `json:"fim"`
	Erro   string `json:"erro"`
	Aviso  string `json:"aviso"`
	Inicio string `json:"inicio"`
}

var (
	tarMu   sync.Mutex
	tarefas []*Tarefa
	tarSeq  int
)

func novaTarefa(tipo, base string) (*Tarefa, error) {
	tarMu.Lock()
	defer tarMu.Unlock()
	for _, t := range tarefas {
		if !t.Fim && strings.EqualFold(t.Base, base) {
			return nil, fmt.Errorf("já existe uma operação em andamento com %s", base)
		}
	}
	tarSeq++
	t := &Tarefa{ID: tarSeq, Tipo: tipo, Base: base, Etapa: "iniciando", Inicio: time.Now().Format("15:04:05")}
	tarefas = append(tarefas, t)
	return t, nil
}

func (t *Tarefa) set(f func(t *Tarefa)) { tarMu.Lock(); f(t); tarMu.Unlock() }

func copiaTarefas() []Tarefa {
	tarMu.Lock()
	defer tarMu.Unlock()
	r := []Tarefa{}
	for _, t := range tarefas {
		r = append(r, *t)
	}
	return r
}

type contador struct {
	io.Reader
	t *Tarefa
}

func (c *contador) Read(p []byte) (int, error) {
	n, err := c.Reader.Read(p)
	c.t.set(func(t *Tarefa) { t.Feito += int64(n) })
	return n, err
}

func sha256Arquivo(p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

func caminhoLocal(nome string) string { return filepath.Join(cfg.Pasta, nome) }

// procura o arquivo na pasta ignorando maiúsculas/minúsculas
func acharLocal(nome string) (string, os.FileInfo) {
	ents, _ := os.ReadDir(cfg.Pasta)
	for _, e := range ents {
		if strings.EqualFold(e.Name(), nome) && !e.IsDir() {
			fi, err := e.Info()
			if err == nil {
				return filepath.Join(cfg.Pasta, e.Name()), fi
			}
		}
	}
	return "", nil
}

// BAIXAR: retira a base da VPS para a pasta de trabalho
func baixar(t *Tarefa, nome string) error {
	if p, _ := acharLocal(nome); p != "" {
		if adotou, err := adotarIgual(t, p, nome); adotou || err != nil {
			return err
		}
	}
	t.set(func(t *Tarefa) { t.Etapa = "baixando" })
	resp, err := api("GET", "/api/bases/"+url.PathEscape(nome)+"/baixar", nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	versao, _ := strconv.Atoi(resp.Header.Get("X-Versao"))
	shaVPS := resp.Header.Get("X-SHA256")
	total, _ := strconv.ParseInt(resp.Header.Get("X-Tamanho"), 10, 64)
	t.set(func(t *Tarefa) { t.Total = total })

	tmp := caminhoLocal(nome) + ".baixando"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	gz, err := gzip.NewReader(resp.Body)
	if err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("resposta inválida da VPS: %v", err)
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), &contador{gz, t})
	f.Close()
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("download interrompido: %v", err)
	}
	sha := hex.EncodeToString(h.Sum(nil))
	if shaVPS != "" && sha != shaVPS {
		os.Remove(tmp)
		return fmt.Errorf("a base chegou corrompida (assinatura diferente). Tente de novo")
	}
	// se já existe um arquivo com esse nome que não foi retirado pelo app, guarda ao lado
	if p, _ := acharLocal(nome); p != "" {
		bak := p + ".antes-" + time.Now().Format("20060102-150405")
		if err := os.Rename(p, bak); err != nil {
			os.Remove(tmp)
			return fmt.Errorf("não consegui substituir %s (está aberto no Ascent?)", filepath.Base(p))
		}
		t.set(func(t *Tarefa) { t.Aviso = "O arquivo que já estava no PC foi guardado como " + filepath.Base(bak) })
	}
	final := caminhoLocal(nome)
	if err := os.Rename(tmp, final); err != nil {
		os.Remove(tmp)
		return err
	}
	fi, _ := os.Stat(final)
	estMu.Lock()
	estado[strings.ToLower(nome)] = &Retirada{Versao: versao, SHA256: sha, Tamanho: fi.Size(), ModTime: fi.ModTime().UnixNano(), Retirada: time.Now().Format("2006-01-02 15:04:05"), Login: eu().Login, Nome: eu().Nome}
	salvarEstado()
	estMu.Unlock()
	return nil
}

// se a cópia do PC já é idêntica à da VPS, só registra a retirada (sem baixar nem duplicar)
func adotarIgual(t *Tarefa, p, nome string) (bool, error) {
	l, err := listarVPS()
	if err != nil {
		return false, err
	}
	var v *BaseVPS
	for i := range l {
		if strings.EqualFold(l[i].Nome, nome) {
			v = &l[i]
		}
	}
	if v == nil || v.SHA256 == "" {
		return false, nil
	}
	t.set(func(t *Tarefa) { t.Etapa = "comparando com a cópia do PC" })
	sha, _, err := sha256Arquivo(p)
	if err != nil || sha != v.SHA256 {
		return false, nil
	}
	if _, err := api("POST", "/api/bases/"+url.PathEscape(v.Nome)+"/retirar", nil, nil); err != nil {
		return true, err
	}
	if filepath.Base(p) != v.Nome {
		os.Rename(p, caminhoLocal(v.Nome))
		p = caminhoLocal(v.Nome)
	}
	fi, _ := os.Stat(p)
	estMu.Lock()
	estado[strings.ToLower(nome)] = &Retirada{Versao: v.Versao, SHA256: sha, Tamanho: fi.Size(), ModTime: fi.ModTime().UnixNano(), Retirada: time.Now().Format("2006-01-02 15:04:05"), Login: eu().Login, Nome: eu().Nome}
	salvarEstado()
	estMu.Unlock()
	t.set(func(t *Tarefa) { t.Aviso = "A cópia do PC já era igual à da VPS: não precisou baixar." })
	return true, nil
}

// ENVIAR: comprime e manda a base em partes; versao = versão em que a cópia foi baseada
func enviar(t *Tarefa, caminho, nome string, versao int) (BaseVPS, error) {
	var res BaseVPS
	if ascentAberto() {
		return res, fmt.Errorf("feche o Ascent antes de devolver/enviar a base")
	}
	t.set(func(t *Tarefa) { t.Etapa = "conferindo o arquivo" })
	sha, tam, err := sha256Arquivo(caminho)
	if err != nil {
		return res, fmt.Errorf("não consegui ler a base: %v", err)
	}
	t.set(func(t *Tarefa) { t.Etapa = "comprimindo"; t.Feito = 0; t.Total = tam })
	gzPath := filepath.Join(os.TempDir(), "ascentbases-"+strconv.Itoa(t.ID)+".gz")
	defer os.Remove(gzPath)
	if err := comprimir(caminho, gzPath, t); err != nil {
		return res, err
	}
	// conferir se o arquivo não mudou durante a compressão
	if sha2, _, _ := sha256Arquivo(caminho); sha2 != sha {
		return res, fmt.Errorf("a base mudou enquanto era preparada. O Ascent está aberto?")
	}
	var ini struct{ ID string }
	if _, err := api("POST", "/api/envio", nil, &ini); err != nil {
		return res, err
	}
	gzf, err := os.Open(gzPath)
	if err != nil {
		return res, err
	}
	defer gzf.Close()
	fi, _ := gzf.Stat()
	total := fi.Size()
	t.set(func(t *Tarefa) { t.Etapa = "enviando"; t.Feito = 0; t.Total = total })
	var pos int64
	falhas := 0
	buf := make([]byte, tamParte)
	for pos < total {
		n, _ := gzf.ReadAt(buf, pos)
		_, err := api("PUT", fmt.Sprintf("/api/envio/%s?pos=%d", ini.ID, pos), bytes.NewReader(buf[:n]), nil)
		if err != nil {
			var ea *ErroAPI
			if errors.As(err, &ea) && ea.Status == 409 { // servidor diz onde parou
				if p, e2 := strconv.ParseInt(ea.Msg, 10, 64); e2 == nil {
					pos = p
					continue
				}
			}
			falhas++
			if falhas > 8 {
				return res, fmt.Errorf("envio falhou várias vezes: %v", err)
			}
			t.set(func(t *Tarefa) { t.Etapa = fmt.Sprintf("conexão falhou, tentando de novo (%d)", falhas) })
			time.Sleep(time.Duration(falhas*3) * time.Second)
			continue
		}
		falhas = 0
		pos += int64(n)
		t.set(func(t *Tarefa) { t.Etapa = "enviando"; t.Feito = pos })
	}
	t.set(func(t *Tarefa) { t.Etapa = "VPS conferindo a base" })
	q := url.Values{"nome": {nome}, "versao": {strconv.Itoa(versao)}, "sha256": {sha}}
	_, err = api("POST", "/api/envio/"+ini.ID+"/fim?"+q.Encode(), nil, &res)
	return res, err
}

func comprimir(orig, dest string, t *Tarefa) error {
	in, err := os.Open(orig)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	gz, _ := gzip.NewWriterLevel(out, 6)
	_, err = io.Copy(gz, &contador{in, t})
	if e := gz.Close(); err == nil {
		err = e
	}
	if e := out.Close(); err == nil {
		err = e
	}
	return err
}

// envia um arquivo da pasta (base nova ou substituição confirmada)
func enviarDoPC(t *Tarefa, nome string, versao int) error {
	p, _ := acharLocal(nome)
	if p == "" {
		return fmt.Errorf("arquivo não encontrado na pasta")
	}
	_, err := enviar(t, p, filepath.Base(p), versao)
	var ea *ErroAPI
	if errors.As(err, &ea) && ea.Status == 409 {
		return fmt.Errorf("CONFLITO: %s", ea.Msg)
	}
	if err == nil {
		estMu.Lock()
		delete(estado, strings.ToLower(nome))
		salvarEstado()
		estMu.Unlock()
		t.set(func(t *Tarefa) { t.Aviso = "Enviada. A cópia continua no PC." })
	}
	return err
}

// DEVOLVER: base retirada por este PC
func devolver(t *Tarefa, nome string) error {
	estMu.Lock()
	r := estado[strings.ToLower(nome)]
	estMu.Unlock()
	if r == nil {
		return fmt.Errorf("esta base não foi retirada por este PC")
	}
	if r.Login != "" && r.Login != eu().Login {
		return fmt.Errorf("esta base foi retirada por %s neste PC. Entre com o login dele para devolver", r.Nome)
	}
	p, _ := acharLocal(nome)
	if p == "" {
		return fmt.Errorf("o arquivo da base não está mais na pasta")
	}
	if ascentAberto() {
		return fmt.Errorf("feche o Ascent antes de devolver a base")
	}
	t.set(func(t *Tarefa) { t.Etapa = "conferindo se houve alteração" })
	sha, _, err := sha256Arquivo(p)
	if err != nil {
		return err
	}
	if sha == r.SHA256 {
		// não mudou: só libera na VPS e apaga a cópia
		if _, err := api("POST", "/api/bases/"+url.PathEscape(nome)+"/liberar", nil, nil); err != nil {
			return err
		}
		t.set(func(t *Tarefa) { t.Aviso = "A base não tinha alterações. Foi só liberada na VPS." })
	} else {
		if _, err := enviar(t, p, nome, r.Versao); err != nil {
			var ea *ErroAPI
			if errors.As(err, &ea) && ea.Status == 409 {
				return fmt.Errorf("CONFLITO: %s A cópia deste PC foi mantida na pasta.", ea.Msg)
			}
			return err
		}
	}
	if err := os.Remove(p); err != nil {
		t.set(func(t *Tarefa) { t.Aviso = "Devolvida, mas não consegui apagar a cópia local: " + err.Error() })
	}
	estMu.Lock()
	delete(estado, strings.ToLower(nome))
	salvarEstado()
	estMu.Unlock()
	return nil
}

// ---------- visão combinada para a tela ----------

type Linha struct {
	Nome     string   `json:"nome"`
	Situacao string   `json:"situacao"` // comigo, outro, livre, local_solta, so_local, sumiu
	VPS      *BaseVPS `json:"vps"`
	Local    *struct {
		Tamanho  int64  `json:"tamanho"`
		Alterado string `json:"alterado"`
	} `json:"local"`
	Mudou    bool   `json:"mudou"`
	PorLogin string `json:"por_login"`
	Retirada string `json:"retirada"`
	VersaoPC int    `json:"versao_pc"`
}

func montarLista() ([]Linha, string) {
	vps, err := listarVPS()
	erroVPS := ""
	if err != nil {
		erroVPS = err.Error()
	}
	m := map[string]*Linha{}
	for i := range vps {
		b := vps[i]
		m[strings.ToLower(b.Nome)] = &Linha{Nome: b.Nome, VPS: &b}
	}
	ents, _ := os.ReadDir(cfg.Pasta)
	for _, e := range ents {
		if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".fdb") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		k := strings.ToLower(e.Name())
		l := m[k]
		if l == nil {
			l = &Linha{Nome: e.Name()}
			m[k] = l
		}
		l.Local = &struct {
			Tamanho  int64  `json:"tamanho"`
			Alterado string `json:"alterado"`
		}{fi.Size(), fi.ModTime().Format("2006-01-02 15:04:05")}
	}
	estMu.Lock()
	for k, r := range estado {
		l := m[k]
		if l == nil {
			continue
		}
		l.Retirada = r.Retirada
		l.VersaoPC = r.Versao
		if r.Login != "" && r.Login != eu().Login {
			l.PorLogin = r.Nome
		}
		if l.Local != nil {
			if _, fi := acharLocal(l.Nome); fi != nil {
				l.Mudou = fi.ModTime().UnixNano() != r.ModTime || fi.Size() != r.Tamanho
			}
		}
	}
	estMu.Unlock()
	var out []Linha
	for k, l := range m {
		estMu.Lock()
		_, retirada := estado[k]
		estMu.Unlock()
		switch {
		case retirada && l.VPS == nil && l.Local != nil:
			l.Situacao = "apagada"
		case retirada && l.PorLogin != "":
			l.Situacao = "outro_login"
		case retirada && l.Local != nil:
			l.Situacao = "comigo"
		case retirada:
			l.Situacao = "sumiu"
		case l.VPS != nil && l.Local != nil:
			l.Situacao = "local_solta"
		case l.VPS != nil && len(l.VPS.Com) > 0:
			l.Situacao = "outro"
		case l.VPS != nil:
			l.Situacao = "livre"
		default:
			l.Situacao = "so_local"
		}
		out = append(out, *l)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Nome) < strings.ToLower(out[j].Nome) })
	return out, erroVPS
}

// ---------- servidor local da tela ----------

func jsonResp(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(v)
}

func protegido(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Host != porta || r.Header.Get("X-App") != "1" {
			http.Error(w, "proibido", 403)
			return
		}
		h(w, r)
	}
}

func iniciarTarefa(w http.ResponseWriter, tipo, nome string, f func(t *Tarefa) error) {
	t, err := novaTarefa(tipo, nome)
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	go func() {
		err := f(t)
		t.set(func(t *Tarefa) {
			t.Fim = true
			t.Etapa = "concluído"
			if err != nil {
				t.Erro = err.Error()
				t.Etapa = "erro"
			}
		})
	}()
	jsonResp(w, map[string]int{"id": t.ID})
}

func nomeValido(n string) bool {
	return n != "" && !strings.ContainsAny(n, `/\:`) && strings.EqualFold(filepath.Ext(n), ".fdb")
}

func rotas() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		b, _ := webFS.ReadFile("index.html")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(b)
	})
	mux.HandleFunc("/l/estado", protegido(func(w http.ResponseWriter, r *http.Request) {
		base := map[string]any{"pasta": cfg.Pasta, "ascent": ascentAberto(), "tarefas": copiaTarefas(), "atualizacao": estadoAtualizacao()}
		var u Usuario
		_, err := api("GET", "/api/eu", nil, &u)
		var ea *ErroAPI
		if errors.As(err, &ea) && ea.Status == 401 || tokenAtual() == "" {
			var st struct{ Precisa bool }
			api("GET", "/api/setup", nil, &st)
			base["logado"] = false
			base["precisa_setup"] = st.Precisa
			jsonResp(w, base)
			return
		}
		if err != nil {
			base["logado"] = true
			base["usuario"] = eu()
			base["erro"] = err.Error()
			base["bases"] = []Linha{}
			jsonResp(w, base)
			return
		}
		sesMu.Lock()
		euAtual = u
		sesMu.Unlock()
		base["logado"] = true
		base["usuario"] = u
		if !u.Trocar {
			lista, erro := montarLista()
			base["bases"], base["erro"] = lista, erro
		}
		jsonResp(w, base)
	}))
	// login, ativação do administrador, troca de senha, sair
	repassar := func(caminho string, guardaToken bool) http.HandlerFunc {
		return protegido(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" {
				http.Error(w, "pedido inválido", 400)
				return
			}
			corpo, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
			var out map[string]any
			_, err := api("POST", caminho, strings.NewReader(string(corpo)), &out)
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			if guardaToken {
				if t, ok := out["token"].(string); ok {
					definirToken(t)
					delete(out, "token")
					go verificarAtualizacao()
				}
			}
			jsonResp(w, out)
		})
	}
	mux.HandleFunc("/l/login", repassar("/api/login", true))
	mux.HandleFunc("/l/setup", repassar("/api/setup", true))
	mux.HandleFunc("/l/senha", repassar("/api/senha", false))
	mux.HandleFunc("/l/sair", protegido(func(w http.ResponseWriter, r *http.Request) {
		api("POST", "/api/sair", nil, nil)
		definirToken("")
		sesMu.Lock()
		euAtual = Usuario{}
		sesMu.Unlock()
		jsonResp(w, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("/l/usuarios", protegido(func(w http.ResponseWriter, r *http.Request) {
		var out any
		var err error
		if r.Method == "POST" {
			corpo, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
			_, err = api("POST", "/api/usuarios", strings.NewReader(string(corpo)), &out)
		} else {
			_, err = api("GET", "/api/usuarios", nil, &out)
		}
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		jsonResp(w, out)
	}))
	mux.HandleFunc("/l/log", protegido(func(w http.ResponseWriter, r *http.Request) {
		var l []map[string]any
		q := "/api/log?limite=500"
		if b := r.URL.Query().Get("base"); b != "" {
			q += "&base=" + url.QueryEscape(b)
		}
		if _, err := api("GET", q, nil, &l); err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		jsonResp(w, l)
	}))
	mux.HandleFunc("/l/baixar", protegido(func(w http.ResponseWriter, r *http.Request) {
		nome := r.URL.Query().Get("nome")
		if !nomeValido(nome) || r.Method != "POST" {
			http.Error(w, "pedido inválido", 400)
			return
		}
		iniciarTarefa(w, "baixar", nome, func(t *Tarefa) error { return baixar(t, nome) })
	}))
	mux.HandleFunc("/l/devolver", protegido(func(w http.ResponseWriter, r *http.Request) {
		nome := r.URL.Query().Get("nome")
		if !nomeValido(nome) || r.Method != "POST" {
			http.Error(w, "pedido inválido", 400)
			return
		}
		iniciarTarefa(w, "devolver", nome, func(t *Tarefa) error { return devolver(t, nome) })
	}))
	// enviar base que está só no PC (nova) ou substituir a da VPS por uma cópia solta (migração)
	mux.HandleFunc("/l/enviar", protegido(func(w http.ResponseWriter, r *http.Request) {
		nome := r.URL.Query().Get("nome")
		versao, err := strconv.Atoi(r.URL.Query().Get("versao"))
		if !nomeValido(nome) || r.Method != "POST" || err != nil {
			http.Error(w, "pedido inválido", 400)
			return
		}
		iniciarTarefa(w, "enviar", nome, func(t *Tarefa) error { return enviarDoPC(t, nome, versao) })
	}))
	// enviar de uma vez todas as bases que estão só neste PC (uma por vez, em fila)
	mux.HandleFunc("/l/enviar_todas", protegido(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.Error(w, "pedido inválido", 400)
			return
		}
		if ascentAberto() {
			http.Error(w, "Feche o Ascent antes de enviar as bases.", 409)
			return
		}
		lista, erro := montarLista()
		if erro != "" {
			http.Error(w, "Sem conexão com a VPS: "+erro, 502)
			return
		}
		var fila []*Tarefa
		for _, l := range lista {
			if l.Situacao != "so_local" {
				continue
			}
			t, err := novaTarefa("enviar", l.Nome)
			if err != nil {
				continue
			}
			t.set(func(t *Tarefa) { t.Etapa = "na fila" })
			fila = append(fila, t)
		}
		go func() {
			for _, t := range fila {
				err := enviarDoPC(t, t.Base, 0)
				t.set(func(t *Tarefa) {
					t.Fim = true
					t.Etapa = "concluído"
					if err != nil {
						t.Erro = err.Error()
						t.Etapa = "erro"
					}
				})
			}
		}()
		jsonResp(w, map[string]int{"quantidade": len(fila)})
	}))
	mux.HandleFunc("/l/verificar", protegido(func(w http.ResponseWriter, r *http.Request) {
		verificarAtualizacao()
		jsonResp(w, estadoAtualizacao())
	}))
	mux.HandleFunc("/l/atualizar", protegido(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.Error(w, "pedido inválido", 400)
			return
		}
		for _, t := range copiaTarefas() {
			if !t.Fim {
				http.Error(w, "Espere terminar os envios e downloads em andamento antes de atualizar.", 409)
				return
			}
		}
		if err := atualizarPrograma(); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		jsonResp(w, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("/l/apagar", protegido(func(w http.ResponseWriter, r *http.Request) {
		nome := r.URL.Query().Get("nome")
		if !nomeValido(nome) || r.Method != "POST" {
			http.Error(w, "pedido inválido", 400)
			return
		}
		if _, err := api("DELETE", "/api/bases/"+url.PathEscape(nome), nil, nil); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		estMu.Lock()
		delete(estado, strings.ToLower(nome))
		salvarEstado()
		estMu.Unlock()
		jsonResp(w, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("/l/liberar", protegido(func(w http.ResponseWriter, r *http.Request) {
		nome := r.URL.Query().Get("nome")
		if !nomeValido(nome) || r.Method != "POST" {
			http.Error(w, "pedido inválido", 400)
			return
		}
		if _, err := api("POST", "/api/bases/"+url.PathEscape(nome)+"/liberar", nil, nil); err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		estMu.Lock()
		delete(estado, strings.ToLower(nome))
		salvarEstado()
		estMu.Unlock()
		jsonResp(w, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("/l/abrirpasta", protegido(func(w http.ResponseWriter, r *http.Request) {
		abrirPasta(cfg.Pasta)
		jsonResp(w, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("/l/limpar", protegido(func(w http.ResponseWriter, r *http.Request) {
		tarMu.Lock()
		var f []*Tarefa
		for _, t := range tarefas {
			if !t.Fim {
				f = append(f, t)
			}
		}
		tarefas = f
		tarMu.Unlock()
		jsonResp(w, map[string]bool{"ok": true})
	}))
	return mux
}

// ---------- lembrete ao fechar o Ascent ----------

func vigiarAscent() {
	aberto := ascentAberto()
	for {
		time.Sleep(3 * time.Second)
		agora := ascentAberto()
		if aberto && !agora {
			var pendentes []string
			estMu.Lock()
			for k, r := range estado {
				_ = k
				p, fi := acharLocal(k)
				if p != "" && (fi.ModTime().UnixNano() != r.ModTime || fi.Size() != r.Tamanho) {
					pendentes = append(pendentes, filepath.Base(p))
				}
			}
			estMu.Unlock()
			if len(pendentes) > 0 {
				sort.Strings(pendentes)
				msg := "Estas bases têm alterações que ainda não foram devolvidas para a VPS:\n\n• " +
					strings.Join(pendentes, "\n• ") +
					"\n\nQuando terminar de usar, devolva pelo programa Ascent Bases.\n\nAbrir o programa agora?"
				go func() {
					if perguntar("Ascent Bases - lembrete", msg) {
						abrirJanela()
					}
				}()
			}
		}
		aberto = agora
	}
}

func abrirJanela() { abrirApp("http://" + porta + "/") }

var (
	ouvinte             net.Listener
	saindoParaAtualizar bool
)

func main() {
	aposAtualizar := len(os.Args) > 1 && os.Args[1] == "--apos-atualizar"
	ln, err := net.Listen("tcp", porta)
	for i := 0; err != nil && aposAtualizar && i < 40; i++ { // o programa antigo ainda está fechando
		time.Sleep(250 * time.Millisecond)
		ln, err = net.Listen("tcp", porta)
	}
	if err != nil {
		// já está rodando: só abre a janela
		abrirJanela()
		return
	}
	if err := carregarConfig(); err != nil {
		avisar("Ascent Bases", err.Error())
		return
	}
	os.MkdirAll(pastaDados(), 0755)
	if lf, err := os.OpenFile(filepath.Join(pastaDados(), "programa.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644); err == nil {
		log.SetOutput(lf)
	}
	carregarEstado()
	carregarSessao()
	ouvinte = ln
	go limparAntigo()
	go vigiarAscent()
	go vigiarAtualizacoes()
	if len(os.Args) < 2 || os.Args[1] != "--oculto" {
		go func() { time.Sleep(300 * time.Millisecond); abrirJanela() }()
	}
	log.Println("iniciado, pasta:", cfg.Pasta)
	err = http.Serve(ln, rotas())
	if saindoParaAtualizar {
		select {} // a troca de versão termina o processo
	}
	log.Fatal(err)
}
