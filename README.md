# SZU 宿舍电量提醒 · Go 2.0.1

查询深圳大学宿舍电量，经 Server酱 Turbo 发送微信日报。程序为单个可执行文件，无需安装 Python、Go 或额外的桌面框架。运行时需要能访问校园电控系统，公网用于微信推送和可选天气数据。

## 从 Python 版升级

1. 退出旧程序，备份原目录，尤其是 `config.json`、`electricity_history.csv` 和 `last_success_date.txt*`。
2. 从 [GitHub Releases](https://github.com/ljj13/SZU-electricity-reporter/releases) 下载相应架构的 Windows ZIP 或 Linux tar.gz，核对 SHA256SUMS 后解压。也可单独下载可执行文件。
3. 将程序放进旧配置所在的可写目录。Windows 文件改名为 `szu-reporter.exe`，Linux 改名为 `szu-reporter` 并执行 `chmod +x szu-reporter`。程序按可执行文件所在目录查找配置、日志和历史记录。
4. 先执行 `--dry-run --once` 核对日志，再替换启动项。Windows 使用下方任务脚本重新注册。Linux 使用新版部署脚本或更新手工 cron 命令。请勿同时运行两套定时任务。

兼容 v1 的 JSON 行注释、未知配置字段、旧版 SendKey URL、纯日期或 JSON 成功记录和备用日期凭据。配置键区分大小写，重复键及与标准字段仅大小写不同的键会被拒绝。支持带时间的旧日期。旧 CSV 缺少 `interval_days` 时按相邻日期计算跨度，仅有月日的日期按当前月份推断年份。写入前保留上一版 `.csv.bak`，恢复有效备份时将损坏原件保存在 `.csv.corrupt`。旧版日志若曾外发，建议更换 SendKey。

## 首次使用

### Windows

双击程序，填写房间、楼栋、client 和推送参数。可选择楼栋或直接输入 ID。配置窗口支持测试推送、保存和保存并运行。测试推送会真实发送一条微信。再次编辑可运行 `.\szu-reporter.exe --configure`。

在项目根目录运行以下命令，默认注册登录及每日 9 时触发的单次任务。可指定 `-DailyHour 10` 或 `-ExePath`。已有同名 Python 任务会被替换。

```powershell
powershell -ExecutionPolicy Bypass -File .\deploy\windows\install_scheduled_task.ps1
powershell -ExecutionPolicy Bypass -File .\deploy\windows\uninstall_scheduled_task.ps1
```

第二条仅用于卸载。旧的 VBS 启动方式仍可使用 `deploy/windows/start_silent.vbs`。

### Linux 安装方式

**Debian / Ubuntu** 可用 `dpkg --print-architecture` 查询 amd64、arm64 或 armhf（ARMv7 硬浮点）。以 amd64 为例，在下载目录运行：

```bash
sudo apt install ./szu-reporter-linux-amd64.deb
szu-reporter --configure
# 编辑配置后再执行
szu-reporter --self-check
szu-reporter --dry-run --once
```

仅安装软件包时需要管理员权限。日常以普通用户运行，默认数据目录为 `$HOME/.local/share/szu-reporter`，支持 `XDG_DATA_HOME`。升级时可把旧配置、历史和成功凭据复制到此目录，或让每次调用都指定 `SZU_REPORTER_DIR` 指向旧目录。软件包不自动注册 cron、不修改代理，不会在安装时发送微信。

**通用 Linux 压缩包** 包含程序、说明和部署脚本，适合单板机或希望直接沿用旧目录的用户。无后缀文件是独立可执行程序。解压或改名为 `szu-reporter` 后运行：


```bash
./szu-reporter --configure        # 打开配置窗口，无桌面时生成缺失的模板
# 编辑 config.json
./szu-reporter --dry-run --once
./szu-reporter --once
```

Linux 支持 amd64、arm64、armv7。二进制为未签名构建，请先核对 SHA256SUMS。

### Linux 单板机部署

普通设备可以直接运行程序。需要原有 ShellCrash 专用代理和 cron 自愈时，在独立暂存目录放置 `szu-reporter`、`docs/config.example.json` 和 `deploy/` 后执行：

```bash
bash deploy/board-install.sh "$PWD"
```

安装依赖 Bash、GNU coreutils、flock、cron、awk、现有 ShellCrash 内核和订阅。可通过 `CORE_SRC`、`SC_CONFIG` 指定来源。安装到 `$HOME/szu-electricity-reporter`，保留配置和数据，自测后更新 cron。每日 09:00–12:45 每 15 分钟触发一次，开机补跑，成功后当天跳过。运行超时默认 600 秒，15 秒后强制停止。出口在 `$HOME/.local/lib/szu-egress`，可运行其中的 `status.sh` 或 `stop.sh`，节点详情使用 jq。安装回滚不修改原 Python 虚拟环境。

Windows 远程部署前将下载的 Linux 文件保留原名放进项目 `dist/`。运行 `pwsh -File deploy/deploy.ps1 -Board <地址> -User <用户>`，可传 `-KeyPath`。未指定密钥时优先使用已有的 `~/.ssh/id_ed25519_eaidk310_codex`，否则使用默认 SSH 身份。首次连接采用 accept-new，已知主机密钥变更时拒绝连接。脚本按远程 CPU 选择二进制，只上传部署白名单中的文件。

## 日报与网络

- 收集剩余电量和累计购电量，按日期排序、去重，充值计入实际日耗。缺日按抄表跨度分摊。最近三个有效正日耗的中位数用于估算达到预留阈值的时间，至少需要两个样本。
- 日报含明细表、QuickChart 余额及用电量/气温双轴图、周末与工作日比较、最近七天平均、极值、月度汇总、气温相关性和高温日比较。天气及历史保存失败时仍可推送。图表链接包含用电和温度数据，加载图片时由 QuickChart 处理。
- 校园查询强制直连。公网按配置尝试代理和直连，忽略环境代理。推送发出后失去确认或收到 HTTP 408、5xx不会在本轮立即重试。Server酱不提供客户端幂等保证，后续定时重试仍可能重复。
- 每日成功后保存 `last_success_date.txt` 和 `last_success_date.txt.receipt`。两份都无法写入时只有常驻进程能继续去重。日志按日轮转，保留七天。失败可查 `last_error.txt` 和 `electricity.log`。

## 配置说明（`config.json`）

`config.json` 支持 `//` 注释，真实的 `config.json` 已被 `.gitignore` 忽略。仓库提供 [docs/config.example.json](docs/config.example.json) 作为参考。

天气位置固定为南山区深圳大学，无需配置城市。旧版无效的 `city` 字段已移除；旧配置中若仍有该字段，读取和保存时会自动清理。

**基础参数：**

| 参数 | 说明 | 获取方式 / 默认值 |
|------|------|------------------|
| room_name | 房间号 | 抓包获取（必填） |
| room_id | 楼栋 ID | 抓包获取（必填） |
| client | 内网 IP | 抓包获取（必填） |
| interval_day | 拉取最近天数 | 14 |
| remind_daily | 每日自动提醒 | false |
| server_chan_key | Server酱 SendKey | 空（`SCT...`） |
| remind_time | 每日提醒时间（0-23 时） | 9 |
| dry_run | 只抓取、保存和分析，不发送微信 | false |
| low_power_threshold | 低电量阈值 | 20 |

**抓包方法：** 校内网打开 http://192.168.84.3:9090/cgcSims/ ，F12 → Network，选好宿舍后点查询，查看 `selectList.do` 的 POST 参数中的 `roomId`、`roomName`、`client`。

**网络出口参数（可选，默认值即可适配受限网络环境下的 Linux / 单板设备）：**

| 参数 | 说明 | 默认值 |
|------|------|--------|
| proxy_url | 本机专用出口代理地址 | `http://127.0.0.1:7899` |
| proxy_fallback_url | 备用代理地址 | `http://127.0.0.1:7890` |
| server_chan_egress | Server酱出口尝试顺序 | `proxy,fallback,direct` |
| weather_egress | 天气接口出口尝试顺序 | `proxy,fallback,direct` |
| push_retries | 每个出口尝试次数（1-5） | 2 |
| push_timeout | 单次请求超时时间（秒） | 20 |

---

## 命令行参数一览

| 参数 | 说明 |
|------|------|
| `--self-check` | 离线检查已有配置及历史文件，并验证样例计算。允许文件缺失，不更新历史或发送请求 |
| `--version` | 显示当前版本号并退出 |
| `--once` | 执行一次后立即退出，供 Windows 任务计划程序或 Linux cron 调用 |
| `--dry-run` | 每次都执行抓取、计算并更新 CSV（包括当天已成功推送的情况），不发送微信、不写入或覆盖当日成功状态 |
| `--force` | 忽略今日已成功执行的记录，强制运行一次 |
| `--test-push` | 仅发送一条标注为测试的消息以验证推送通道连通性，不写入成功状态，不影响当日正式日报 |
| `--quiet` | 关闭 stdout 输出（用于 Linux cron 或静默后台调用，应用日志仍正常记入 `electricity.log`） |
| `--configure` | Windows 打开原生配置窗口，Linux 桌面可选用系统 Tcl/Tk 8.5+（tclsh），不可用时创建缺失的模板并显示路径 |

退出码为 0 表示完成或跳过，1 为任务失败，2 为取消配置、配置或参数错误，3 为测试推送失败。`--dry-run` 与 `--test-push` 互斥。使用 `remind_daily` 常驻时启动立即运行一次，之后在本地时间指定整点运行。单实例锁与 v1 共用。

## 源码构建与验证

完整打包需 Linux 环境的 zip、unzip、tar 和 dpkg-deb。使用 Go 1.26 或更高版本，CI 使用 Go 1.27。入口在 `cmd/szu-reporter`，实现和测试在 `internal/reporter`。开发时可用 `SZU_REPORTER_DIR` 指定独立的可写目录，避免使用真实配置。

```bash
go test ./...
go vet ./...
go build -trimpath -ldflags="-s -w" -o szu-reporter ./cmd/szu-reporter
bash deploy/build.sh             # 生成五个目标的文件与 SHA256SUMS
bash deploy/test-packages.sh     # 解包并检查安装包与二进制文件
bash deploy/test-install.sh      # 在 Linux x86-64 运行隔离部署测试
```

`internal/reporter/testdata/v1.jsonl` 收录 v1.1.2 的 80 组抄表与预测结果，供 Go 测试对照。网络测试使用本机 HTTP 替身。推送 v2 标签会构建附件并创建 GitHub Release 草稿，正式发布前需复核。
