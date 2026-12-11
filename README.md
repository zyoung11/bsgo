# bsgo

**中文版本**: [README_CN.md](README_CN.md)

bsgo is a Windows system tray supervisor for a local [basalt](https://github.com/jesdga95/basalt) server
It is one Go program with one dependency
It starts `basalt serve`, reads the loaded model, and loads or unloads that model on click

## How it works

- bsgo starts `bin\basalt.exe serve` with `--config` and `--python`
- it passes no `--host` and no `--port`, so `basalt_config.json` stays the single source of the address
- `basalt serve` runs the Python server as a child, which starts `basalt --serve` on the first request
- bsgo reads `server.host` and `server.port` from `basalt_config.json` to build the URL it polls
- bsgo puts `basalt.exe` in a job object with `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`, so ending bsgo ends the whole chain
- when an api key file exists bsgo passes `--api-key-file` to basalt and sends `Authorization: Bearer` on its own requests
- bsgo reads `GET /v1/models` every second and takes the row whose `status.value` is `loaded`
- bsgo captures the child's stdout and stderr into a 256 KiB ring buffer and serves the tail on a port the operating system hands out free
- bsgo listens on one port only, that log page; every other port belongs to basalt

## Features

- Loads and unloads the model through `POST /models/load` and `POST /models/unload`
- Shows the loaded model in the tray
- Restarts basalt from the tray after an edit to `basalt_config.json`
- Opens the basalt web page in the default browser
- Serves a log page that refreshes every 2 seconds
- Starts with Windows through a Startup folder shortcut
- Runs without a console window
- Shows a message box with the log tail when basalt does not answer `/health` within 120 seconds

## Download

An x64 `bsgo.exe` is attached to each [release](https://github.com/zyoung11/bsgo/releases)

## Build

Dependencies: a Go toolchain that satisfies `go.mod`, and `rsrc` to regenerate the file icon

```bash
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -H windowsgui" -o bsgo.exe .
```

The file icon comes from `rsrc_windows_amd64.syso`, generated from `assets/basalt.ico`
The tray icon comes from the same file through `go:embed`

## Usage

```bash
bsgo.exe
```

The program takes no arguments
It writes `config.json` beside itself on the first run

### Menu

| Item | Function |
|------|------|
| `● <model>` | Click to unload the loaded model |
| `<model>` | Click to load the model |
| Web Interface | Open the basalt page |
| Refresh | Reload `config.json` and restart basalt |
| View Log | Open the log page |
| Auto Startup | Write or remove the Startup folder shortcut |
| Exit | Stop basalt and quit |

## Configuration

Two files, one per side
`config.json` sits beside `bsgo.exe` and describes the tray
`basalt_config.json` sits in the basalt folder and describes the server
bsgo reads the second one and never writes to it

### config.json

```json
{
  "basaltDir": "D:/Apps/basalt-v0.7.2-windows-x64",
  "autoStartEnabled": false
}
```

| Field | Function |
|---|---|
| `basaltDir` | basalt folder, forward slashes, empty means the folder holding `bsgo.exe` |
| `apiKeyFile` | api key file, empty means `api_key` inside the basalt folder |
| `autoStartEnabled` | state of the Startup folder shortcut |

bsgo writes this file on the first run and never overwrites an existing one

The key is the first line of that file, trimmed, which is what basalt's `api_key_of` does with what `api_key_from_file` reads

A missing default means no key and stays quiet; a missing path you set warns

bsgo passes basalt `--api-key-file` only when it read a key, because basalt refuses an empty first line and exits

The Startup shortcut is the truth about autostart: at every start bsgo compares it with this field and takes the shortcut's answer

The model read interval is 1 second and the log page port is whatever the operating system offers, so neither appears here

### basalt_config.json

```json
{
  "version": 2,
  "models": [
    {
      "model": "models/Qwen4-35B-A3B.basalt",
      "alias": "Qwen4-35B-A3B",
      "gpu": "0",
      "max-context": 262144,
      "kv": "nvfp4",
      "vision": "dynamic"
    }
  ],
  "engine": { "resident-experts": true },
  "server": { "host": "0.0.0.0", "port": 8080, "lazy": true }
}
```

| Field | Function |
|---|---|
| `models[].model` | the `.basalt` file, relative to the basalt folder |
| `models[].alias` | the name a request puts in `model`, and the name the tray shows |
| `models[].gpu` | cards to use, numbered as `nvidia-smi` numbers them |
| `models[].max-context` | longest context, capped by the model's own maximum |
| `models[].kv` | KV storage precision, `nvfp4` takes about a quarter of `fp16` per position |
| `models[].vision` | `dynamic` encodes images inside the engine process |
| `engine.resident-experts` | holds the experts that do not fit in VRAM in system RAM |
| `server.host` | `127.0.0.1` for this PC only, `0.0.0.0` also on the network |
| `server.port` | the API port a client connects to |
| `server.lazy` | start with no model loaded, load on the first request |

bsgo reads only `server.host` and `server.port`, both for building the URL it polls

Edit this file, then click Refresh in the tray to restart basalt on the new settings

### Where each setting goes

| Setting | Where |
|---|---|
| where basalt lives | `config.json`, key `basaltDir` |
| api key file | `config.json`, key `apiKeyFile` |
| start with Windows | `config.json`, key `autoStartEnabled` |
| model file, context, KV precision | `basalt_config.json`, key `models[]` |
| listen address and port | `basalt_config.json`, keys `server.host` and `server.port` |
| load on demand | `basalt_config.json`, key `server.lazy` |
| free VRAM after idle | `basalt_config.json`, key `models[].idle-unload` |
| one request at a time | `basalt_config.json`, key `models[].max-running`, default `1` |

### basalt folder

It must hold `bin\basalt.exe`, `basalt_config.json` and a `.venv` with the 9 packages from `requirements.txt` installed

An api key file goes beside them as `api_key`, one line, the key alone

basalt's server needs Python 3.12 or newer

```bash
cd <basaltDir>
uv venv --managed-python --relocatable --link-mode copy --python 3.12.0 .venv
uv pip install -r requirements.txt
```

A client on another PC points at that machine's address, for example `http://192.168.1.50:8080/v1`

## Limitations

- Windows only, every file carries `//go:build windows`
- basalt takes the key on the command line only, so bsgo passes `--api-key-file` and `basalt_config.json` stays key-free
- `/health` and the page need no key, every other endpoint does, so a key bsgo lacks turns the tray idle
- basalt's server is Python, so the basalt folder needs an interpreter and the 9 packages in `requirements.txt`
- `idle-sleep` and `model-cache-mib` are Linux-only in basalt, Windows falls back to `idle-unload`
- Two instances need two `port` values in `basalt_config.json`, the log page port picks itself
- A log page port the operating system will not give up disables the log page only, a taken `port` stops basalt

## License

MIT, see [LICENSE](LICENSE)