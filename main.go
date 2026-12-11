//go:build windows

// Command bsgo supervises a local basalt server from the Windows system tray: it starts
// `basalt serve`, reports which model is loaded, and loads or unloads that model on click.
package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/getlantern/systray"
)

//go:embed assets/basalt.ico
var iconData []byte

//go:embed default_config.json
var defaultConfigData []byte

const (
	pollInterval      = time.Second
	basaltDefaultHost = "127.0.0.1"
	basaltDefaultPort = 8080
	startupTimeout    = 120 * time.Second
)

// Config is the content of config.json, which sits beside the executable. It holds two settings:
// where basalt lives, and whether the program starts with Windows. Everything about basalt
// itself lives in basalt_config.json, and the model read interval and the log port need no
// configuration at all. An empty BasaltDir means the directory holding the executable, so
// dropping this program into a basalt install needs no configuration at all.
type Config struct {
	BasaltDir        string `json:"basaltDir"`
	ApiKeyFile       string `json:"apiKeyFile"`
	AutoStartEnabled bool   `json:"autoStartEnabled"`
}

// basaltConfig is the part of basalt_config.json bsgo reads: the address the server binds.
type basaltConfig struct {
	Server struct {
		Host string `json:"host"`
		Port int    `json:"port"`
	} `json:"server"`
}

// Paths holds the resolved locations of a basalt install.
type Paths struct {
	Root      string
	Engine    string
	Python    string
	ServerCfg string
}

var (
	config Config
	paths  Paths
	exeDir string

	serverHost string
	serverPort int

	apiKey     string
	apiKeyPath string

	modelsMu   sync.RWMutex
	loaded     string
	listedRows []modelRow

	menu struct {
		model     *systray.MenuItem
		web       *systray.MenuItem
		refresh   *systray.MenuItem
		viewLog   *systray.MenuItem
		autoStart *systray.MenuItem
		quit      *systray.MenuItem
	}
)

func main() {
	hideConsole()
	log.SetOutput(&priorityWriter{primary: os.Stdout, secondary: serverLog})

	exe, err := os.Executable()
	if err != nil {
		fatalExit("Startup", "cannot find this executable: %v", err)
	}
	exeDir = filepath.Dir(exe)
	if err := os.Chdir(exeDir); err != nil {
		log.Printf("[!] cannot enter %s: %v", exeDir, err)
	}

	if err := loadConfig(); err != nil {
		fatalExit("Config", "cannot load config.json: %v", err)
	}
	if err := resolvePaths(); err != nil {
		fatalExit("Config", "%v", err)
	}
	readApiKey()

	regEnabled, _ := isAutoStartEnabled()
	if regEnabled != config.AutoStartEnabled {
		config.AutoStartEnabled = regEnabled
		saveConfig()
	}

	port, err := initLogViewer()
	if err != nil {
		log.Printf("[!] log viewer did not start: %v", err)
		logViewerURL = ""
	} else {
		logViewerURL = fmt.Sprintf("http://127.0.0.1:%d/log/view", port)
		log.Printf("[i] log page %s", logViewerURL)
	}

	if err := engine.start(); err != nil {
		fatalExit("Startup", "cannot start basalt\n\n%v", err)
	}
	if err := waitForServer(startupTimeout, engine.exited()); err != nil {
		fatalExit("Startup", "basalt did not become ready\n\n%v\n\n%v", err, serverLog.String())
	}
	log.Printf("[+] basalt is up on %s", serverOrigin())

	systray.Run(onReady, onExit)
}

func onReady() {
	systray.SetIcon(iconData)
	systray.SetTitle("bsgo")
	systray.SetTooltip("bsgo basalt supervisor")

	buildMenu()
	refreshMenu()

	go trackModels()

	log.Printf("[i] serving %s from %s", serverOrigin(), paths.Root)
}

func onExit() {
	if err := engine.stop(); err != nil {
		log.Printf("[-] shutdown: %v", err)
	}
	closeKillJob()
}

func buildMenu() {
	menu.model = systray.AddMenuItem("Idle", "Click to load or unload the model")
	systray.AddSeparator()
	menu.web = systray.AddMenuItem("Web Interface", "Open the basalt page")
	menu.refresh = systray.AddMenuItem("Refresh", "Reload config.json and restart basalt")
	menu.viewLog = systray.AddMenuItem("View Log", "Show basalt output")
	menu.autoStart = systray.AddMenuItem("Auto Startup", "Start with Windows")
	systray.AddSeparator()
	menu.quit = systray.AddMenuItem("Exit", "Quit bsgo and stop basalt")

	go func() {
		for range menu.model.ClickedCh {
			toggleModel()
		}
	}()

	go func() {
		for range menu.web.ClickedCh {
			openURL(serverOrigin() + "/")
		}
	}()

	go func() {
		for range menu.refresh.ClickedCh {
			refresh()
		}
	}()

	go func() {
		for range menu.viewLog.ClickedCh {
			openURL(logViewerURL)
		}
	}()

	go func() {
		for range menu.autoStart.ClickedCh {
			config.AutoStartEnabled = !config.AutoStartEnabled
			if err := setAutoStart(config.AutoStartEnabled); err != nil {
				log.Printf("[-] autostart: %v", err)
				config.AutoStartEnabled = !config.AutoStartEnabled
			}
			saveConfig()
			refreshMenu()
		}
	}()

	go func() {
		for range menu.quit.ClickedCh {
			systray.Quit()
		}
	}()
}

func refreshMenu() {
	modelsMu.RLock()
	loadedNow := loaded
	rows := len(listedRows)
	modelsMu.RUnlock()

	switch {
	case loadedNow != "":
		menu.model.SetTitle("● " + loadedNow)
		menu.model.SetTooltip("Click to unload " + loadedNow)
	case rows > 0:
		menu.model.SetTitle(unloadedName())
		menu.model.SetTooltip("Click to load " + unloadedName())
	default:
		menu.model.SetTitle("Idle")
		menu.model.SetTooltip("No model listed by the server")
	}
	menu.model.Enable()

	if config.AutoStartEnabled {
		menu.autoStart.SetTitle("✓ Auto Startup")
	} else {
		menu.autoStart.SetTitle("Auto Startup")
	}
}

func loadConfig() error {
	data, err := os.ReadFile("config.json")
	if err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("read: %w", err)
		}
		if err := json.Unmarshal(defaultConfigData, &config); err != nil {
			return fmt.Errorf("embedded default: %w", err)
		}
		return saveConfig()
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return fmt.Errorf("parse: %w", err)
	}
	return nil
}

func saveConfig() error {
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("encode: %w", err)
	}
	return os.WriteFile("config.json", data, 0o644)
}

func resolvePaths() error {
	root := config.BasaltDir
	if root == "" {
		root = exeDir
	}

	paths = Paths{
		Root:      root,
		Engine:    filepath.Join(root, "bin", "basalt.exe"),
		Python:    filepath.Join(root, ".venv", "Scripts", "python.exe"),
		ServerCfg: filepath.Join(root, "basalt_config.json"),
	}
	if _, err := os.Stat(paths.Engine); err != nil {
		return fmt.Errorf("no engine at %s; set basaltDir in config.json to the basalt folder", paths.Engine)
	}
	if _, err := os.Stat(paths.ServerCfg); err != nil {
		return fmt.Errorf("no server config at %s", paths.ServerCfg)
	}
	if _, err := os.Stat(paths.Python); err != nil {
		log.Printf("[!] no venv at %s; basalt falls back to the Python on PATH", paths.Python)
	}
	return readServerAddress()
}

// readServerAddress reads the address basalt binds from basalt_config.json, so the tray polls the
// port the server really listens on and bsgo passes no --host and no --port.
func readServerAddress() error {
	data, err := os.ReadFile(paths.ServerCfg)
	if err != nil {
		return fmt.Errorf("read %s: %w", paths.ServerCfg, err)
	}
	var cfg basaltConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return fmt.Errorf("parse %s: %w", paths.ServerCfg, err)
	}

	serverHost, serverPort = cfg.Server.Host, cfg.Server.Port
	if serverHost == "" {
		serverHost = basaltDefaultHost
	}
	if serverPort == 0 {
		serverPort = basaltDefaultPort
	}
	if serverHost != basaltDefaultHost && serverHost != "localhost" {
		log.Printf("[!] basalt listens on %s without an api-key: every device on the network can use it", serverHost)
	}
	return nil
}

// readApiKey picks the key basalt and bsgo share. An explicit ApiKeyFile must exist; without one
// the default is api_key inside the basalt folder, and a missing default simply means no key. The
// key is the first line trimmed, which is what basalt's api_key_of does with what api_key_from_file
// reads.
func readApiKey() {
	path := config.ApiKeyFile
	explicit := path != ""
	if !explicit {
		path = filepath.Join(paths.Root, "api_key")
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if explicit {
			log.Printf("[!] no api key file at %s", path)
		}
		return
	}

	line, _, _ := strings.Cut(string(data), "\n")
	apiKey = strings.TrimSpace(line)
	if apiKey == "" {
		log.Printf("[!] %s holds no key in its first line", path)
		return
	}
	apiKeyPath = path
	log.Printf("[i] api key from %s", path)
}

// serverOrigin is the address a client on this PC reaches basalt at: a wildcard bind address
// reads as loopback, as basalt's own page does.
func serverOrigin() string {
	host := serverHost
	if host == "0.0.0.0" || host == "::" {
		host = basaltDefaultHost
	}
	return fmt.Sprintf("http://%s:%d", host, serverPort)
}

func toggleModel() {
	modelsMu.RLock()
	loadedNow := loaded
	modelsMu.RUnlock()

	if loadedNow != "" {
		if err := unloadModel(loadedNow); err != nil {
			log.Printf("[-] unload %s: %v", loadedNow, err)
		}
		return
	}

	name := unloadedName()
	if name == "" {
		log.Printf("[!] nothing to load")
		return
	}
	if err := loadModel(name); err != nil {
		log.Printf("[-] load %s: %v", name, err)
	}
}

func unloadedName() string {
	modelsMu.RLock()
	defer modelsMu.RUnlock()
	for _, row := range listedRows {
		if row.Status.Value != "loaded" {
			return row.ID
		}
	}
	return ""
}

func trackModels() {
	pollModels()

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for range ticker.C {
		pollModels()
	}
}

func pollModels() {
	rows, err := listModels()
	if err != nil {
		return
	}
	loadedNow := ""
	for _, row := range rows {
		if row.Status.Value == "loaded" {
			loadedNow = row.ID
			break
		}
	}

	modelsMu.Lock()
	changed := loaded != loadedNow
	loaded = loadedNow
	listedRows = rows
	modelsMu.Unlock()

	if changed {
		refreshMenu()
	}
}

func refresh() {
	menu.refresh.SetTitle("Refreshing…")
	menu.refresh.Disable()
	serverLog.Reset()
	log.Printf("[i] restarting basalt")

	err := engine.restart()
	if err != nil {
		log.Printf("[-] restart: %v", err)
		openURL(logViewerURL)
		time.Sleep(2 * time.Second)
	}
	menu.refresh.SetTitle("Refresh")
	menu.refresh.Enable()
}
