package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// versão do programa: definida na compilação (-ldflags "-X main.versao=1.2.3")
var versao = "0.0.0"

type InfoAtualizacao struct {
	Versao    string `json:"versao"`
	SHA256    string `json:"sha256"`
	Tamanho   int64  `json:"tamanho"`
	Publicado string `json:"publicado"`
}

var (
	atuMu      sync.Mutex
	atuNova    *InfoAtualizacao
	atuAndando bool
	atuErro    string
)

func numerosVersao(v string) [3]int {
	var r [3]int
	for i, p := range strings.SplitN(strings.TrimPrefix(v, "v"), ".", 3) {
		r[i], _ = strconv.Atoi(strings.TrimFunc(p, func(c rune) bool { return c < '0' || c > '9' }))
	}
	return r
}

func maisNova(a, b string) bool { // a > b ?
	x, y := numerosVersao(a), numerosVersao(b)
	for i := 0; i < 3; i++ {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}

func verificarAtualizacao() {
	if tokenAtual() == "" {
		return
	}
	var info InfoAtualizacao
	if _, err := api("GET", "/api/atualizacao", nil, &info); err != nil {
		return
	}
	atuMu.Lock()
	if info.Versao != "" && maisNova(info.Versao, versao) {
		atuNova = &info
	} else {
		atuNova = nil
	}
	atuMu.Unlock()
}

var ultimaVerif time.Time

func vigiarAtualizacoes() {
	for {
		if time.Since(ultimaVerif) > 15*time.Minute {
			ultimaVerif = time.Now()
			verificarAtualizacao()
		}
		time.Sleep(time.Minute)
	}
}

func estadoAtualizacao() map[string]any {
	atuMu.Lock()
	defer atuMu.Unlock()
	r := map[string]any{"versao": versao, "andando": atuAndando, "erro": atuErro}
	if atuNova != nil {
		r["nova"] = atuNova
	}
	return r
}

// baixa a versão nova, confere a assinatura e troca o executável; depois reinicia o programa
func atualizarPrograma() error {
	atuMu.Lock()
	info := atuNova
	if info == nil || atuAndando {
		atuMu.Unlock()
		return fmt.Errorf("não há atualização disponível")
	}
	atuAndando, atuErro = true, ""
	atuMu.Unlock()
	falhar := func(err error) error {
		atuMu.Lock()
		atuAndando, atuErro = false, err.Error()
		atuMu.Unlock()
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return falhar(err)
	}
	dir := filepath.Dir(exe)
	novo := filepath.Join(dir, "AscentBases.novo.exe")
	resp, err := api("GET", "/api/atualizacao/baixar", nil, nil)
	if err != nil {
		return falhar(err)
	}
	defer resp.Body.Close()
	f, err := os.OpenFile(novo, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0755)
	if err != nil {
		return falhar(fmt.Errorf("não consegui gravar a atualização: %v", err))
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), resp.Body)
	f.Close()
	if err != nil {
		os.Remove(novo)
		return falhar(fmt.Errorf("download da atualização interrompido: %v", err))
	}
	if hex.EncodeToString(h.Sum(nil)) != info.SHA256 {
		os.Remove(novo)
		return falhar(fmt.Errorf("a atualização chegou corrompida, tente de novo"))
	}
	velho := filepath.Join(dir, "AscentBases.antigo.exe")
	os.Remove(velho)
	if err := os.Rename(exe, velho); err != nil {
		os.Remove(novo)
		return falhar(fmt.Errorf("não consegui trocar o programa: %v", err))
	}
	if err := os.Rename(novo, exe); err != nil {
		os.Rename(velho, exe)
		return falhar(fmt.Errorf("não consegui trocar o programa: %v", err))
	}
	go func() {
		time.Sleep(500 * time.Millisecond) // deixa a resposta chegar na tela
		saindoParaAtualizar = true
		if ouvinte != nil {
			ouvinte.Close()
		}
		exec.Command(exe, "--apos-atualizar").Start()
		os.Exit(0)
	}()
	return nil
}

// na primeira execução depois de atualizar, apaga o executável antigo
func limparAntigo() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	velho := filepath.Join(filepath.Dir(exe), "AscentBases.antigo.exe")
	for i := 0; i < 20; i++ {
		if _, err := os.Stat(velho); err != nil || os.Remove(velho) == nil {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}
