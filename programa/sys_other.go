//go:build !windows

package main

import (
	"log"
	"os"
	"path/filepath"
)

// versões para testes fora do Windows
func avisar(titulo, msg string)         { log.Println("AVISO:", titulo, msg) }
func perguntar(titulo, msg string) bool { log.Println("PERGUNTA:", titulo, msg); return false }
func ascentAberto() bool {
	_, err := os.Stat(filepath.Join(os.TempDir(), "ascent-aberto"))
	return err == nil
}
func pastaDocumentos() string { return filepath.Join(os.Getenv("HOME"), "Documents") }
func pastaDados() string {
	if d := os.Getenv("ASCENTBASES_DADOS"); d != "" {
		return d
	}
	return filepath.Join(os.Getenv("HOME"), ".ascentbases")
}
func abrirApp(u string)   { log.Println("abrir", u) }
func abrirPasta(p string) { log.Println("abrir pasta", p) }
