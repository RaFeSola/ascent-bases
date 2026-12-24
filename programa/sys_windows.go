//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var (
	user32      = syscall.NewLazyDLL("user32.dll")
	pMessageBox = user32.NewProc("MessageBoxW")
)

const (
	mbOK          = 0x0
	mbYesNo       = 0x4
	mbIconInfo    = 0x40
	mbTopmost     = 0x40000
	mbSetFg       = 0x10000
	idYes         = 6
	createNoWindw = 0x08000000
)

func caixa(titulo, msg string, flags uintptr) int {
	t, _ := syscall.UTF16PtrFromString(titulo)
	m, _ := syscall.UTF16PtrFromString(msg)
	r, _, _ := pMessageBox.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), flags|mbIconInfo|mbTopmost|mbSetFg)
	return int(r)
}

func avisar(titulo, msg string)         { caixa(titulo, msg, mbOK) }
func perguntar(titulo, msg string) bool { return caixa(titulo, msg, mbYesNo) == idYes }

// processo do Ascent: masvb32.exe
func ascentAberto() bool {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(snap)
	var pe syscall.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = syscall.Process32First(snap, &pe); err == nil; err = syscall.Process32Next(snap, &pe) {
		if strings.EqualFold(syscall.UTF16ToString(pe.ExeFile[:]), "masvb32.exe") {
			return true
		}
	}
	return false
}

func pastaDocumentos() string {
	return filepath.Join(os.Getenv("USERPROFILE"), "Documents")
}

func pastaDados() string {
	return filepath.Join(os.Getenv("APPDATA"), "AscentBases")
}

func semJanela(c *exec.Cmd) *exec.Cmd {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindw}
	return c
}

// abre como janela de aplicativo no Edge; se não houver Edge, no navegador padrão
func abrirApp(u string) {
	for _, base := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LOCALAPPDATA")} {
		edge := filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe")
		if _, err := os.Stat(edge); err == nil {
			if exec.Command(edge, "--app="+u, "--window-size=1150,760").Start() == nil {
				return
			}
		}
	}
	semJanela(exec.Command("rundll32", "url.dll,FileProtocolHandler", u)).Start()
}

func abrirPasta(p string) { exec.Command("explorer", p).Start() }
