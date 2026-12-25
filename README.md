# SZU 宿舍电量微信提醒

自动查询深圳大学宿舍电量，通过 Server酱 Turbo 推送至微信，包含电量趋势图表、气温关联和用电预测。
支持 Windows（双击 exe、配置窗口、任务计划）与 Linux / 单板计算机（可配置网络出口、多级代理回退、cron 调度与自愈）。

## 功能

- 每日自动查询宿舍用电数据
- 剩余电量 / 用电量折线图（QuickChart 云端渲染，Y 轴自适应）
- 用电量图表叠加气温双轴对比
- 基于最近 3 个有效日耗中位数的充值预测：抵抗单日尖峰，同时跟随持续上涨或下降的用电趋势
- Open-Meteo Forecast API 获取最近 14 天及当天气温，自动关联每天用电；位置固定为深圳大学南山校区，无需配置城市
- 相邻抄表记录间隔多天时自动按日均折算用电量，支持乱序、跨年和重复日期
- 用电规律分析（周末 vs 工作日、周均、月度趋势、气温相关性）
- 历史数据持久化（CSV 文件，自动去重与补全）
- Server酱 Turbo 微信推送
- 每天最多成功推送一次，开机触发与定时触发共享同一状态，失败不占名额
- `--dry-run` 每次都执行完整演练（即使当天已成功推送），不发送微信、不覆盖当天成功状态
- 配置读取与字段类型校验覆盖损坏文件、非 UTF-8、非法 JSON、错误类型等异常，并返回明确错误信息
- 单日电量数据也能正常推送日报，自动省略不可用的用电量图表
- **Windows 支持**：双击 exe、Tkinter 配置窗口、任务计划程序安装与卸载脚本
- **Linux 支持**：网络出口多级回退策略（直连/专用代理/备用代理）、专用回环代理（127.0.0.1:7899）、cron 09:00~12:45 每 15 分钟重试、自愈机制与全套单元测试

## 平台与运行方式

### 方式一：Windows 快速开始（exe 版）

1. 从 [Releases](https://github.com/ljj13/SZU-electricity-reporter/releases) 下载 `szu-electricity-reporter.exe`
2. 把 exe 放到一个固定文件夹
3. 双击运行，首次会弹出配置窗口
4. 填写房间号、楼栋 ID、client、Server酱 SendKey 等信息后保存
5. exe 会把配置记录到同目录的 `config.json`，之后双击即可按配置运行

### 方式二：Windows 源码运行与任务计划

#### 1. 安装依赖

```bash
pip install requests schedule numpy
```

#### 2. 配置 config.json

参考下方配置说明或直接运行生成模板：

```bash
python main.py --configure
```

#### 3. 自动运行（Windows 任务计划）

源码版推荐使用 Windows 任务计划，执行结束自动退出，不长驻后台：

```powershell
powershell -ExecutionPolicy Bypass -File .\deploy\windows\install_scheduled_task.ps1
```

修改执行时间（例如每日 10:00）：

```powershell
powershell -ExecutionPolicy Bypass -File .\deploy\windows\install_scheduled_task.ps1 -DailyHour 10
```

卸载任务计划：

```powershell
powershell -ExecutionPolicy Bypass -File .\deploy\windows\uninstall_scheduled_task.ps1
```

#### 4. 打包 exe（可选）

```bash
pip install pyinstaller
pyinstaller --onefile --noconsole --name szu-electricity-reporter --hidden-import tkinter main.py
```

---

### 方式三：Linux / 单板计算机 / 服务器部署

在受限校园网环境下（例如校园内网接口可达，但公网出口到微信推送接口被阻断），程序支持将网络出口配置化：

```
校园内网 192.168.84.3:9090  ── 强制 direct（显式无代理，不受环境变量影响）
sctapi.ftqq.com（Server酱） ── proxy(127.0.0.1:7899) -> fallback(127.0.0.1:7890) -> direct
api.open-meteo.com（天气）  ── proxy(127.0.0.1:7899) -> fallback(127.0.0.1:7890) -> direct（失败软降级）
```

- 核心出网采用显式 `Session(trust_env=False)`，绝不读写系统全局代理，不影响主机其他服务。
- 专用回环代理（`127.0.0.1:7899`，位于 `deploy/egress-*.sh`）复用现有代理内核与订阅，仅路由 IPv6 节点直达目标。

#### 1. Linux 设备端安装

从 [Releases](https://github.com/ljj13/SZU-electricity-reporter/releases/latest) 下载，使用 `sha256sum -c SHA256SUMS --ignore-missing` 核对下载文件。

- x86-64 桌面或服务器（glibc 2.35 及以上）可解压 `szu-electricity-reporter-linux-x86_64.tar.gz`，将 `docs/config.example.json` 复制为可执行文件同目录的 `config.json` 并填写，运行 `./szu-electricity-reporter --dry-run --once`。已有配置请保留。
- ARM 和其他支持 Python 3.10–3.13 的设备可用 `szu-electricity-reporter-linux-source.tar.gz`。解压后进入项目目录，创建虚拟环境、安装 `requirements.txt`，再运行 `python main.py --dry-run --once`。
- 下方自动部署脚本适用于已有 ShellCrash 内核与订阅的设备。请从独立的源码暂存目录运行，预装 `flock`、GNU coreutils 和 cron。升级前要为现有虚拟环境的临时备份预留空间，使用普通目录形式的 `.venv`。

```bash
# 复制源码到目标设备目录后执行
bash deploy/board-install.sh /path/to/staging
```

或使用 Windows 管理机通过 PowerShell 一键远程部署：

```powershell
pwsh -File deploy/deploy.ps1 -Board <设备IP> -User <用户名>
```

#### 2. Linux cron 调度

安装脚本使用当前用户的 `$HOME`，在应用目录创建或复用 `.venv`，安装依赖并运行自测。请预先安装 Python 3、venv、pip、GNU timeout 和 cron。自测通过后才更新带有项目标记的任务块。读取已有任务失败时会中止安装。默认运行超时为 600 秒，收到 TERM 后再等待 15 秒，仍未退出则强制结束。

安装脚本会自动配置 crontab：

```cron
# 09:00 起每 15 分钟重试至 12:45，成功一次后自动跳过；开机自动补跑与出口自愈
@reboot sleep 60 && $HOME/.local/lib/szu-egress/start.sh >/dev/null 2>&1
@reboot sleep 90 && $HOME/szu-electricity-reporter/deploy/run-once.sh
*/15 9-12 * * * $HOME/szu-electricity-reporter/deploy/run-once.sh
```

- `deploy/run-once.sh` 具备出口未监听自动拉起自愈、日志自动轮转（≤512KB）、600 秒硬超时兜底和退出码透传。

#### 3. 常用运维与验证命令

```bash
python main.py --dry-run --once      # 全流程抓取与分析演练（每天都执行；不发微信、不占名额）
python main.py --test-push           # 受控连通性测试（发送一条标注测试的消息，不占日报名额）
python main.py --once                # 触发一次日常推送（受每日去重约束）
python main.py --once --force        # 忽略今日记录强制推送一次
python -m unittest discover -s tests -t .  # 运行全套 147 项自动化测试

bash ~/.local/lib/szu-egress/status.sh  # 检查出口状态与内网/Server酱/天气三目标连通性
bash ~/.local/lib/szu-egress/stop.sh    # 停止专用出口（回滚用）
```

---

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
| `--version` | 显示当前版本号并退出 |
| `--once` | 执行一次后立即退出，供 Windows 任务计划程序或 Linux cron 调用 |
| `--dry-run` | 每次都执行抓取、计算并更新 CSV（包括当天已成功推送的情况），不发送微信、不写入或覆盖当日成功状态 |
| `--force` | 忽略今日已成功执行的记录，强制运行一次 |
| `--test-push` | 仅发送一条标注为测试的消息以验证推送通道连通性，不写入成功状态，不影响当日正式日报 |
| `--quiet` | 关闭 stdout 输出（用于 Linux cron 或静默后台调用，应用日志仍正常记入 `electricity.log`） |
| `--configure` | 打开 Tkinter 配置窗口并保存 `config.json`（支持 Windows 桌面） |

---

## 项目结构

| 路径 | 用途 |
| --- | --- |
| [main.py](main.py) | 命令行入口和定时调度 |
| [szu_reporter/](szu_reporter/) | 电量采集、天气、分析、图表、推送、配置和运行状态 |
| [deploy/](deploy/) | Linux 安装、cron、代理管理和 PowerShell 远程部署 |
| [deploy/windows/](deploy/windows/) | Windows 任务计划安装、卸载和静默启动 |
| [docs/](docs/) | 示例配置和验证记录 |
| [tests/](tests/) | 单元测试和部署回归测试 |
| [.github/workflows/](.github/workflows/) | 跨平台测试和 Windows EXE 打包 |

源码升级时请完整更新项目，保留根目录下的 `config.json`、历史 CSV 和运行状态。Linux 用户若手动配置了 cron，请将原来的 `run-once.sh` 路径改为 `deploy/run-once.sh`。使用安装脚本升级会自动更新项目任务。

---

## 注意事项

- 旧版调试日志可能含完整 SendKey。不要公开历史日志，若曾分享则请更换 SendKey 和可能受影响的代理凭据。
- 正式推送成功后另存 `last_success_date.txt.receipt`，只记录日期。主状态和备用记录任一有效即可去重。两者都无法写入时仅能在当前进程内去重，应尽快修复磁盘或权限问题。手动重发请用 `--force`。

- `--dry-run` 和 `--test-push` 互斥。配置中开启 `dry_run` 时，测试推送也会被拒绝，退出码为 2。
- CSV 保存完整日期和抄表间隔 `interval_days`。跨日用电按区间平均分配到各自然日，旧版 CSV 按相邻记录推算间隔。只有月日的旧记录仍需推断年份。
- 更新历史前会保留上一版 `electricity_history.csv.bak`。若当前文件损坏且备份有效，会将损坏内容保存为 `.csv.corrupt` 再恢复备份。没有可用备份时保留原文件并记录错误。

- 必须在深大校内网环境下运行（用于访问 SIMS 内网电费系统）。
- `client` 值（内网 IP）可能会发生变化，查询失败时重新抓包更新即可。
- Server酱 Turbo 免费版有每日推送配额限制。
- 每日去重状态保存在 `last_success_date.txt`，失败信息保存在 `last_error.txt`（成功后自动归档为 `last_error.resolved.txt`）。
- 多日无抄表记录时，区间总耗电会按实际相隔天数折算为日均用电量记录，不会全部算到某一天。
- **已知限制（POST 超时与跨周期重试）**：因 Server酱 Turbo API 不支持客户端幂等凭据，若推送时遭遇 `ReadTimeout`（请求发出但等待服务商确认超时），程序单次内严禁即时重试与出口轮转，以避免配额耗尽与消息风暴；跨周期（后续 cron 重试）按 At-Least-Once 保障不漏报，若前一次超时实际已由微信送达，跨周期重试可能产生重复通知。
- 缺少 `config.json` 时会自动生成模板；配置损坏或字段非法时会输出具体错误并以配置错误码退出。
