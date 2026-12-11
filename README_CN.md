# bsgo

bsgo 是 Windows 系统托盘里管理本地 [basalt](https://github.com/jesdga95/basalt) 服务器的程序
一个 Go 程序，一个依赖
它启动 `basalt serve`，读出当前加载的模型，点击托盘那一行就加载或卸载

## 工作原理

- bsgo 用 `--config` 和 `--python` 启动 `bin\basalt.exe serve`
- 它不传 `--host` 也不传 `--port`，所以地址的唯一来源是 `basalt_config.json`
- `basalt serve` 把 Python 服务器当子进程起，Python 服务器在第一个请求到达时才起 `basalt --serve`
- bsgo 从 `basalt_config.json` 读 `server.host` 和 `server.port`，用它拼出要轮询的地址
- bsgo 把 `basalt.exe` 放进一个带 `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` 的 Job Object，所以 bsgo 结束就带走整条链
- 密钥文件存在时，bsgo 给 basalt 传 `--api-key-file`，自己的请求带 `Authorization: Bearer`
- bsgo 每秒读一次 `GET /v1/models`，取 `status.value` 为 `loaded` 的那一行
- bsgo 把子进程的 stdout 和 stderr 收进一个 256 KiB 的环形缓冲，尾部挂在一个操作系统白送的端口上
- bsgo 只监听一个端口，就是那个日志页，其余端口都归 basalt

## 功能

- 通过 `POST /models/load` 和 `POST /models/unload` 加载与卸载模型
- 在托盘上显示当前加载的模型
- 改完 `basalt_config.json` 后从托盘重启 basalt
- 用默认浏览器打开 basalt 的网页
- 提供一个每 2 秒刷新的日志页
- 通过启动文件夹的快捷方式随 Windows 启动
- 运行时没有控制台窗口
- basalt 在 120 秒内没答 `/health` 就弹消息框，附上日志尾部

## 下载

每个 [release](https://github.com/zyoung11/bsgo/releases) 附带 x64 的 `bsgo.exe`

## 构建

依赖：满足 `go.mod` 的 Go 工具链，重新生成文件图标要 `rsrc`

```bash
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -H windowsgui" -o bsgo.exe .
```

文件图标来自 `rsrc_windows_amd64.syso`，由 `assets/basalt.ico` 生成
托盘图标来自同一个文件，走 `go:embed`

## 用法

```bash
bsgo.exe
```

程序不接受参数
首次运行会在自己旁边写出 `config.json`

### 菜单

| 菜单项 | 作用 |
|------|------|
| `● <模型名>` | 点击卸载已加载的模型 |
| `<模型名>` | 点击加载模型 |
| Web Interface | 打开 basalt 的网页 |
| Refresh | 重读 `config.json` 并重启 basalt |
| View Log | 打开日志页 |
| Auto Startup | 写入或移除启动文件夹的快捷方式 |
| Exit | 停止 basalt 并退出 |

## 配置

两个文件，一边一个
`config.json` 在 `bsgo.exe` 旁边，描述托盘
`basalt_config.json` 在 basalt 文件夹里，描述服务器
bsgo 读第二个文件，从不写它

### config.json

```json
{
  "basaltDir": "D:/Apps/basalt-v0.7.2-windows-x64",
  "autoStartEnabled": false
}
```

| 字段 | 作用 |
|---|---|
| `basaltDir` | basalt 文件夹，用正斜杠，留空表示 `bsgo.exe` 所在的文件夹 |
| `apiKeyFile` | 密钥文件，留空表示 basalt 文件夹里的 `api_key` |
| `autoStartEnabled` | 启动文件夹快捷方式的状态 |

bsgo 首次运行写出这个文件，之后永不覆盖已存在的

密钥就是那个文件的第一行，去掉两端空白，basalt 的 `api_key_of` 对 `api_key_from_file` 读到的东西做的就是这个

默认的密钥文件不存在就是不设密钥，不报错；你指定的路径不存在会告警

bsgo 只在读到密钥时才传 `--api-key-file`，因为 basalt 遇到空的第一行会报错退出

开机自启的真实状态在启动文件夹的快捷方式里：每次启动 bsgo 都拿它和这个字段比，以快捷方式为准

模型轮询间隔是 1 秒，日志页端口由操作系统给，所以这两项都不在这里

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

| 字段 | 作用 |
|---|---|
| `models[].model` | `.basalt` 文件，相对 basalt 文件夹 |
| `models[].alias` | 请求写进 `model` 的名字，也是托盘显示的名字 |
| `models[].gpu` | 用哪几张卡，编号按 `nvidia-smi` 的编号 |
| `models[].max-context` | 最长上下文，受模型自身的上限约束 |
| `models[].kv` | KV 存储精度，`nvfp4` 每个位置约占 `fp16` 的四分之一 |
| `models[].vision` | `dynamic` 表示在引擎进程内编码图片 |
| `engine.resident-experts` | 把显存装不下的专家放在系统内存里 |
| `server.host` | `127.0.0.1` 只服务本机，`0.0.0.0` 也服务局域网 |
| `server.port` | 客户端连接的 API 端口 |
| `server.lazy` | 启动时不加载模型，第一个请求到达时才加载 |

bsgo 只读 `server.host` 和 `server.port`，两个都用来拼轮询地址

改完这个文件要点托盘的 Refresh，basalt 才会用新设置重启

### 每项设置归哪个文件

| 设置 | 位置 |
|---|---|
| basalt 在哪 | `config.json`，键 `basaltDir` |
| 密钥文件 | `config.json`，键 `apiKeyFile` |
| 随 Windows 启动 | `config.json`，键 `autoStartEnabled` |
| 模型文件、上下文、KV 精度 | `basalt_config.json`，键 `models[]` |
| 监听地址与端口 | `basalt_config.json`，键 `server.host` 和 `server.port` |
| 按需加载 | `basalt_config.json`，键 `server.lazy` |
| 空闲后释放显存 | `basalt_config.json`，键 `models[].idle-unload` |
| 一次只跑一个请求 | `basalt_config.json`，键 `models[].max-running`，默认 `1` |

### basalt 文件夹

里面必须有 `bin\basalt.exe`、`basalt_config.json`，以及装好 `requirements.txt` 里 9 个包的 `.venv`

密钥文件放在它们旁边，叫 `api_key`，一行，只写密钥

basalt 的服务器要 Python 3.12 或更新

```bash
cd <basaltDir>
uv venv --managed-python --relocatable --link-mode copy --python 3.12.0 .venv
uv pip install -r requirements.txt
```

另一台电脑上的客户端指向那台机器的地址，例如 `http://192.168.1.50:8080/v1`

## 限制

- 只支持 Windows，每个文件都带 `//go:build windows`
- basalt 的密钥只能走命令行，所以 bsgo 传 `--api-key-file`，`basalt_config.json` 里不放密钥
- `/health` 和网页不要密钥，其余端点都要，所以 bsgo 缺密钥时托盘会没反应
- basalt 的服务器是 Python，所以 basalt 文件夹要一个解释器和 `requirements.txt` 里的 9 个包
- `idle-sleep` 和 `model-cache-mib` 在 basalt 里只支持 Linux，Windows 退回 `idle-unload`
- 跑两个实例要两个不同的 `port`，日志页端口自己挑
- 操作系统给不出日志页端口时只是日志页打不开，`port` 被占则 basalt 起不来

## 许可证

MIT，见 [LICENSE](LICENSE)