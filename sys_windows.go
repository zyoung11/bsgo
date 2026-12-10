//go:build windows

package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

// hideConsole hides the console window of a build that was linked as a console program. A
// windowsgui build has no console, so this returns without doing anything there.
func hideConsole() {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	getConsoleWindow := kernel32.NewProc("GetConsoleWindow")
	hwnd, _, _ := getConsoleWindow.Call()
	if hwnd == 0 {
		return
	}
	user32 := syscall.NewLazyDLL("user32.dll")
	showWindow := user32.NewProc("ShowWindow")
	showWindow.Call(hwnd, 0)
}

// fatalExit shows a message box and ends the process, so a startup failure reaches the user
// although the tray build has no console.
func fatalExit(title, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	user32 := syscall.NewLazyDLL("user32.dll")
	titlePtr, _ := syscall.UTF16PtrFromString("bsgo: " + title)
	textPtr, _ := syscall.UTF16PtrFromString(msg)
	user32.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(textPtr)), uintptr(unsafe.Pointer(titlePtr)), 0x10)
	os.Exit(1)
}

// openURL hands a URL to the default browser. An empty URL does nothing.
func openURL(url string) {
	if url == "" {
		return
	}
	cmd := exec.Command("cmd", "/c", "start", "", url)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		log.Printf("[-] open %s: %v", url, err)
	}
}

func startupShortcutPath() (string, error) {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		return "", fmt.Errorf("APPDATA is not set")
	}
	return filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", "Startup", "bsgo.lnk"), nil
}

// setAutoStart writes or removes the Startup folder shortcut. Windows has no API for creating a
// .lnk, so it goes through WScript.Shell in PowerShell.
func setAutoStart(enabled bool) error {
	shortcutPath, err := startupShortcutPath()
	if err != nil {
		return err
	}
	if !enabled {
		if err := os.Remove(shortcutPath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove: %w", err)
		}
		log.Printf("[+] autostart removed")
		return nil
	}

	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("executable: %w", err)
	}
	psCmd := fmt.Sprintf(
		"$ws = New-Object -ComObject WScript.Shell; $s = $ws.CreateShortcut('%s'); $s.TargetPath = '%s'; $s.WorkingDirectory = '%s'; $s.WindowStyle = 7; $s.Save()",
		shortcutPath, exePath, filepath.Dir(exePath),
	)
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", psCmd)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("create: %w (%s)", err, string(output))
	}
	log.Printf("[+] autostart created")
	return nil
}

func isAutoStartEnabled() (bool, error) {
	shortcutPath, err := startupShortcutPath()
	if err != nil {
		return false, err
	}
	_, err = os.Stat(shortcutPath)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}
