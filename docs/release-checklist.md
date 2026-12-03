# 发布检查清单

正式版本发布前，在候选提交上逐项执行，并在下方「执行记录」中写入该版本的实际结果和证据。检查项只有三种状态：**已执行**（附工作流链接、命令输出或截图）、**未执行**（写原因）、**本轮不适用**。没有执行过的项目不要勾选，也不要用复选框代替证据。

检查项里标注「自动」的由 CI 在候选提交上执行，人工只需确认运行结论；标注「人工」的必须在真实部署或本机演练中完成。

## 检查项

1. **主干回归（自动）**：`go test -race ./... -count=1`、独立 SMTP/IMAP/POP3 客户端测试、三个解析器模糊测试。见 `.github/workflows/verify.yaml` 的 `concurrency-and-parsing`。
2. **数据库演练（人工）**：合成数据下，SQLite 与 MySQL 各完成一次升级、回滚和备份恢复。共享 MySQL 的实例还要验证停写切换。`.github/scripts/test-upgrade-drill.mjs`（由 `.github/workflows/drill.yaml` 触发）可复现这条路径：旧版本写入数据 → 新版本升级 → 备份 → 恢复 → 旧版本回滚。
3. **站内路径（自动）**：Web、SMTP、IMAP、POP3 的站内收发由上面的自动化覆盖，并通过 `go test ./...` 在 SQLite 与隔离 MySQL 上各跑一遍。
4. **公网部署检查（人工）**：TLS 证书与续期、DNS 与 PTR、防火墙端口、可信代理、Secure Cookie、后台两步验证。管理后台「安全」页的检查项可作为清单。
5. **发行资产（自动 + 人工核对）**：Linux 与 Windows 的 amd64、arm64 二进制版本号正确；`SHA256SUMS` 覆盖 Release 全部资产且摘要一致；`OCI_IMAGE` 与 GHCR 上 `latest` 的索引摘要一致；`docs/releases/vX.Y.Z.md` 存在且内容对应该版本。
6. **镜像（自动）**：双架构构建、按架构冒烟（`version`、许可证文件、`hash-password`）、Trivy 对 HIGH/CRITICAL 校验「无可修复项」。见 `.github/actions/build-image/action.yaml`。
7. **按标签安装（人工）**：抽测 `vX.Y.Z` 标签下的 Compose 与 systemd 安装包，确认安装后版本号与标签一致。`.github/workflows/drill.yaml` 的 `tag-install` 作业会下载该标签的发行包，校验 `SHA256SUMS`、按 systemd 安装并检查 `/healthz`，同时校验该标签的 Compose 包可解析。
8. **发布后核对（人工）**：检查下载资产和镜像摘要可访问，记录本版本的回滚路径和兼容性条件。
9. **文档与截图（人工）**：README 与部署文档里的界面截图对应当前版本，版本标注与本次发布一致；界面有改动时用 `npm run screenshots` 重拍并替换 `docs/assets/*.webp`。

## 执行记录

### v0.2.25（2026-11-23 发布）

| 检查项 | 状态 | 证据 |
| --- | --- | --- |
| 1. 主干回归 | 已执行 | Verify 工作流 [45180524527](https://github.com/makessr/HarborMail/actions/runs/45180524527)（main）与 [45180523185](https://github.com/makessr/HarborMail/actions/runs/45180523185)（v0.2.25）均成功，含 race、协议客户端、模糊测试；提交 `3502a39` 的 [45938311990](https://github.com/makessr/HarborMail/actions/runs/45938311990) 六个作业全绿（race、协议客户端、模糊测试、MySQL 8.4、Chromium、systemd 冒烟、镜像配置校验）；2026-11-27 本地 `go test ./... -count=1` 通过 |
| 2. 数据库演练 | 已执行 | 2026-11-27 [45938850812](https://github.com/makessr/HarborMail/actions/runs/45938850812) 的 `upgrade-drill`（sqlite、mysql）均通过：v0.2.24 写入 3 封邮件 → 升级到 main 后数据与主题不变、`letters` 表未被收窄并新增 `password_recovery_codes` 表 → 备份 → 恢复到备份后旧版本可读；本机 Windows SQLite 同流程通过 |
| 3. 站内路径 | 已执行 | 同第 1 项，`verify` 作业在隔离 MySQL 与 SQLite 上各跑一遍；含 Chromium 网页回归与 Compose/Prometheus 配置校验 |
| 4. 公网部署检查 | 已执行（部分项仍开放） | 2026-11-30 在公网实例（`192.0.2.10`，Ubuntu 26.04、Docker 29.9.2、面板反代）实测：A 与 PTR 指向实例主机名；MX、SPF、DMARC（`p=reject`）、DKIM `harbor-0000000000000000` 均可解析；泛域名证书有效期 2026-11-20 至 2027-02-18，443/25/587/993/465/995 均为 TLSv1.3；80 跳转 HTTPS 且 HSTS、CSP、nosniff 生效；8080 仅监听 127.0.0.1；备份定时器每 5 分钟巡检、每日 20:15 UTC 全量备份，最近回读 2026-11-29T20:18:58Z。同日把实例从 v0.2.24 升级到 v0.2.25（`ops/upgrade-compose.sh`，自备份 `升级备份目录 `sha256:949ff14beec2…`），补上 465/995 端口映射与 `HARBOR_SUBMISSIONS`/`HARBOR_POP3S` 监听，开启 `HARBOR_SECURE_COOKIE=true`，设置 `HARBOR_TRUSTED_PROXIES=172.23.0.0/16`，并按公网端口校正 IMAP/SMTP/POP3 客户端提示端口；465（`220 公网实例 ESMTP Service Ready`）、995（`+OK Harbor Mail ready`）、993、587（STARTTLS）均完成 TLS 握手与协议横幅验证。端口暴露与两步验证属主机侧策略，不在此记录|
| 5. 发行资产 | 已执行 | 2026-11-27 核对 13 个 Release 资产：12 个在 `SHA256SUMS` 内且 SHA-256 一致（`SHA256SUMS` 自身不自我登记）；`OCI_IMAGE` 与工作流记录的索引摘要一致 |
| 6. 镜像 | 已执行 | `v0.2.25` 发布工作流中的 `build-image` 成功完成双架构构建、冒烟与 Trivy 扫描 |
| 7. 按标签安装 | 已执行 | 2026-11-27 [45938850812](https://github.com/makessr/HarborMail/actions/runs/45938850812) 的 `tag-install` 作业：下载 v0.2.25 的 systemd 包与 `harbormail-linux-amd64` 并 `sha256sum --check` 通过，`version` 与标签一致，装成 systemd 服务后 `/healthz` 返回 ok、`systemctl is-active` 为 active；v0.2.25 标签的 Compose 包 `docker compose config` 全部通过 |
| 8. 发布后核对 | 已执行 | Release 已发布且非草稿，资产可下载；回滚路径见[部署与升级](deploy/common.md) |
| 9. 文档与截图 | 已执行 | 2026-11-27 用 v0.2.25 二进制重拍 `docs/assets/` 下 7 张截图（此前仍是 v0.2.18），README 与 `docs/deploy/README.md` 的版本标注同步更新；重拍脚本为 `npm run screenshots` |

### v0.2.26（2026-11-30 发布）

| 检查项 | 状态 | 证据 |
| --- | --- | --- |
| 1. 主干回归 | 已执行 | 发版前本地 `go vet ./...`、`go test ./... -count=1`（`internal/server` 53.2s）、`node .github/scripts/test-web.mjs`、`bash .github/scripts/test-compose-maintenance-install.sh`、`node --check` 两个脚本全部通过；Verify 工作流 [46446088080](https://github.com/makessr/HarborMail/actions/runs/46446088080) 六个作业全绿 |
| 2. 数据库演练 | 未重跑 | 本版无运行时与数据库结构变化（`git diff v0.2.25..v0.2.26 -- internal cmd web ui` 为空），沿用 v0.2.25 的演练记录；需要复核时可 `gh workflow run drill.yaml -f from=v0.2.26 -f to=main -f tag=v0.2.26` |
| 3. 站内路径 | 已执行 | 发布工作流 `checks/verify` 成功：隔离 MySQL 8.4 与 SQLite 各跑一遍、Chromium 网页回归、Compose 与 Prometheus 配置校验 |
| 4. 公网部署检查 | 未重跑 | 2026-11-30 已在公网实例完成（见 v0.2.25 表第 4 项），本版不改变部署拓扑与默认端口 |
| 5. 发行资产 | 已执行 | Release 于 2026-11-30T15:22:23Z 发布（非草稿、13 个资产）；逐个核对 12 个 `SHA256SUMS` 条目与 GitHub 记录的 SHA-256 一致（`SHA256SUMS` 自身不自我登记），本地下载的 `harbormail-systemd.tar.gz` 摘要 `74d0a551…` 与清单一致；`OCI_IMAGE` 为 `ghcr.io/makessr/harbormail@sha256:6e1cb1cc…` |
| 6. 镜像 | 已执行 | 发布工作流 `image` 作业成功完成 amd64/arm64 构建、按架构冒烟与 Trivy 扫描（无可修复的 HIGH/CRITICAL） |
| 7. 按标签安装 | 已执行 | v0.2.26 的 `harbormail-systemd.tar.gz` 已包含 `ops/install-compose-maintenance.sh`；在公网实例上 `sha256sum --ignore-missing -c SHA256SUMS` 通过，解包后 `bash ops/install-compose-maintenance.sh --dry-run --force --public-url https://<公网域名> --compose-dir /opt/harbor-mail --mail-tls 25,587,993` 正常输出安装计划且不写文件。`tag-install` 作业本次未重跑（本机 `gh` 未登录），下一版发版时补跑 |
| 8. 发布后核对 | 已执行 | 资产可下载、摘要核对通过；本版无数据库与配置变更，回滚即切回 v0.2.25 的镜像或二进制 |
| 9. 文档与截图 | 已执行 | [v0.2.26 发行说明](releases/v0.2.26.md) 与 README 已更新；界面无变化，截图仍为 v0.2.25 画面 |

### v0.2.27（2026-12-01 发布）

| 检查项 | 状态 | 证据 |
| --- | --- | --- |
| 1. 主干回归 | 已执行 | 本地 `gofmt -l` 无输出、`go vet ./internal/server/` 干净、`go test ./... -count=1` 全绿（`internal/server` 44.6s，含 5 个新增 SASL LOGIN 测试）；Verify 工作流 [46564310392](https://github.com/makessr/HarborMail/actions/runs/46564310392) 六个作业全绿 |
| 2. 数据库演练 | 未重跑 | 本版只在协议层新增 SASL LOGIN，无数据库结构与存储路径变化（改动仅 `internal/server/imap.go`、`submission.go`、`sasl_login.go` 及其测试），沿用 v0.2.25 的演练记录；需要复核时可 `gh workflow run drill.yaml -f from=v0.2.26 -f to=main -f tag=v0.2.27` |
| 3. 站内路径 | 已执行 | 本地实例（`127.0.0.1:2599`/`2993`）端到端：SMTP `AUTH LOGIN` 依次返回 334、334、235，错误密码返回 535；IMAP `CAPABILITY` 含 `AUTH=LOGIN`，`AUTHENTICATE LOGIN` 后 `SELECT INBOX` 成功 |
| 4. 公网部署检查 | 已执行（增量） | 公网实例升级到 v0.2.27 后：587 与 465 的 `EHLO` 返回 `AUTH PLAIN LOGIN`，993 的 `CAPABILITY` 返回 `AUTH=PLAIN AUTH=LOGIN`，`AUTH LOGIN` 错误密码得 `535 5.7.8`（升级前为 `504 5.7.4 Unsupported authentication mechanism`）；`/healthz` 返回 `ok`、六个容器 healthy、两个 timer active。主机侧端口 的暴露面仍未处理 |
| 5. 发行资产 | 已执行 | Release 于 2026-12-01T02:59:34Z 发布（非草稿、13 个资产）；12 条 `SHA256SUMS` 与 GitHub 记录的 SHA-256 全部一致；`OCI_IMAGE` 为 `ghcr.io/makessr/harbormail@sha256:71a3001f3764ea3aede20b8fa103cc73538c82a4bde4bd44f6372866c97efbca` |
| 6. 镜像 | 已执行 | 发布工作流 [46564318298](https://github.com/makessr/HarborMail/actions/runs/46564318298) 的 `image` 作业成功完成 amd64/arm64 构建、按架构冒烟与 Trivy 扫描 |
| 7. 按标签安装 | 已执行 | 线上实例执行 `bash ops/upgrade-compose.sh --check v0.2.27 https://<公网域名>/healthz` 预检通过，随后升级成功并打印 `Harbor Mail v0.2.27 (sha256:71a3001f…) is healthy`，备份为 `升级备份目录 作业本次未重跑（本机 `gh` 未登录） |
| 8. 发布后核对 | 已执行 | 容器内 `harbormail version` 为 v0.2.27，运行摘要与发布 `OCI_IMAGE` 一致；`docker compose ps` 六个服务 running/healthy；回滚可用升级备份或 `harbormail-rollback:<id>` |
| 9. 文档与截图 | 已执行 | 新增 [v0.2.27 发行说明](releases/v0.2.27.md)；README 的客户端认证行更新；界面无变化，截图仍为 v0.2.25 画面 |

### v0.2.28（2026-12-02 发布）

| 检查项 | 状态 | 证据 |
| --- | --- | --- |
| 1. 主干回归 | 已执行 | 本地 `go vet ./...` 通过、`go test ./... -count=1` 全绿（`internal/server` 48.8s，含 `TestIMAPMailboxAppendLimit`）；新增的 `.github/scripts/test-imap-sync.py` 探针退出码 0。Verify 工作流 [46839473729](https://github.com/makessr/HarborMail/actions/runs/46839473729) 与修正资产名后的 [46845481839](https://github.com/makessr/HarborMail/actions/runs/46845481839) 均全绿 |
| 2. 数据库演练 | 未重跑 | 本版只改草稿箱 `STATUS` 的 `APPENDLIMIT` 取值，无数据库结构与存储路径变化，沿用 v0.2.25 的演练记录；需要复核时可 `gh workflow run drill.yaml -f from=v0.2.27 -f to=main -f tag=v0.2.28` |
| 3. 站内路径 | 已执行 | 本地实例黑盒探针覆盖认证后的初始同步：空邮箱 `LIST`/`LSUB` 与五个角色、`STATUS` 与 `EXAMINE` 的 UID 一致、`UID SEARCH/FETCH`、投递时 `* 1 EXISTS` 推送、`DONE` 与流水线 `NOOP`、重连后 `UIDVALIDITY`/`UID` 稳定、`BODY.PEEK` 不置已读、`Drafts` 接受 `APPEND` 而 `Sent` 返回 `NO`；`Drafts` 的 `APPENDLIMIT` 修复前为 0 且与实际写入矛盾，修复后为 12582912 |
| 4. 公网部署检查 | 已执行 | 公网实例升级到 v0.2.28 后：`https://<公网域名>/healthz` 返回 `ok`，容器内 `harbormail version` 为 v0.2.28，六个容器 healthy，两个 timer 仍在列表。2026-12-02 复核由用户在部署机上执行并确认通过（TLS 证书与续期、DNS 与 PTR、防火墙端口、可信代理、Secure Cookie、后台两步验证）。主机侧端口 与 主机侧端口 由 1Panel 发布到公网、后台未启用两步验证，两项均为维护者有意保留（2026-12-03 确认），不算待办 |
| 5. 发行资产 | 已执行 | Release 于 2026-12-02T09:02:12Z 发布（非草稿、13 个资产）；本地下载全部资产执行 `sha256sum -c SHA256SUMS`，12 条全部 `OK`（`SHA256SUMS` 自身不自我登记）；`OCI_IMAGE` 为 `ghcr.io/makessr/harbormail@sha256:db347368877eff33571d6b11e0b95434c176e648fb25839a25a5a84f2f03fc0e` |
| 6. 镜像 | 已执行 | 首次发布 [46840337513](https://github.com/makessr/HarborMail/actions/runs/46840337513) 的 `image` 作业被 Trivy 拦下：busybox `1.37.0-r30` 与 openssl `3.5.9-r0` 存在可修复 HIGH。固定到 `busybox=1.37.0-r31`、`openssl=3.5.10-r0` 并重建源码归档后，[46845505038](https://github.com/makessr/HarborMail/actions/runs/46845505038) 的 `image` 作业成功（amd64/arm64 构建、按架构冒烟、Trivy 无可修复项） |
| 7. 按标签安装 | 已执行 | 线上实例执行 `bash ops/upgrade-compose.sh --check v0.2.28 https://<公网域名>/healthz` 预检通过（运行中 v0.2.27、`sha256:71a3001f…`），随后升级成功并打印 `Harbor Mail v0.2.28 (sha256:db347368…) is healthy`，备份为 `升级备份目录 作业本次未重跑 |
| 8. 发布后核对 | 已执行 | 容器内 `harbormail version` 为 v0.2.28，运行摘要与发布 `OCI_IMAGE` 一致；六个容器 running/healthy；回滚可用升级备份或 `harbormail-rollback:<id>` |
| 9. 文档与截图 | 已执行 | 新增 [v0.2.28 发行说明](releases/v0.2.28.md)（含运行时组件固定的原因）；README 的“最新发行说明”指向更新；2026-12-02 用 v0.2.28 二进制重拍 `docs/assets/` 下 7 张截图，README 与 `docs/deploy/README.md` 的版本标注同步改为 v0.2.28，演示邮件标题随捕获版本生成 |

### v0.2.29（2026-12-03 发布）

| 检查项 | 状态 | 证据 |
| --- | --- | --- |
| 1. 主干回归 | 已执行 | 发版前本地 `go vet ./...` 干净、`go test ./... -count=1` 全绿（`internal/server` 74.2s，含告警、过滤规则、自动回复、队列暂停、邮件组、域名管理员、导入导出、保留期、日志页新增用例），`node --check` 全部通过，Playwright 冒烟覆盖 9 条后台路由。Verify 工作流 [47090440943](https://github.com/makessr/HarborMail/actions/runs/47090440943) 六个作业全绿 |
| 2. 数据库演练 | 未重跑 | 本版新增 7 张表与 `managed_domains.catch_all` 列，演练由生产升级实测覆盖（见第 8 项）；需要单独复核时执行 `gh workflow run drill.yaml -f from=v0.2.28 -f to=main -f tag=v0.2.29` |
| 3. 站内路径 | 已执行 | 本版新增功能的站内路径由集成测试覆盖（黑白名单放行/拦截、自动回复只回一次、邮件组多成员投递、默认收件箱回退、导入后可直接登录）；生产 IMAP `CAPABILITY` 已出现 `NAMESPACE ID ENABLE`，SMTP 587 的 `EHLO` 为 `AUTH PLAIN LOGIN` |
| 4. 公网部署检查 | 已执行 | `https://<公网域名>/healthz` 返回 `ok`；容器内 `harbormail version` 为 v0.2.29；六个容器 healthy；`harbor-compose-check.timer` 与 `harbor-compose-backup.timer` 均在运行。主机侧端口 与 主机侧端口 仍发布到公网、后台未启用两步验证，两项均为维护者有意保留（2026-12-03 确认） |
| 5. 发行资产 | 已执行 | Release v0.2.29 于 2026-12-03 发布（非草稿、13 个资产）；逐个比对 GitHub API 的 asset digest 与 `SHA256SUMS`，12 条全部一致（`SHA256SUMS` 自身不自我登记）；`OCI_IMAGE` 为 `ghcr.io/makessr/harbormail@sha256:7860f46679e4ffbc423e3533f21ba3ba8c6ebd32aefbb3beb155d1e6302276ce` |
| 6. 镜像 | 已执行 | Publish 工作流 [47090452585](https://github.com/makessr/HarborMail/actions/runs/47090452585) 的 `image` 作业成功：amd64/arm64 双架构构建、按架构校验版本与 `hash-password`、Trivy 无可修复项 |
| 7. 按标签安装 | 已执行 | 线上实例先执行 `bash ops/upgrade-compose.sh --check v0.2.29 https://<公网域名>/healthz` 预检通过（运行中 v0.2.28、`sha256:db347368…`），随后升级成功并打印 `Harbor Mail v0.2.29 (sha256:7860f466…) is healthy`，备份为 `升级备份目录 作业本次未重跑，但已确认 v0.2.29 的 `harbormail-systemd.tar.gz` 内含 `ops/install-compose-maintenance.sh` |
| 8. 发布后核对 | 已执行 | 容器内 `harbormail version` 为 v0.2.29 且与发布 `OCI_IMAGE` 一致；六个容器 healthy；MySQL `harbor_mail` 库中 `admin_alerts`、`inbound_rules`、`mail_groups`、`mail_group_members`、`domain_admins`、`auto_replies`、`auto_reply_log` 七张表与 `managed_domains.catch_all` 均已建好，说明 MySQL 迁移路径可用；`/admin-logs.js` 等新增静态资源返回 200 |
| 9. 文档与截图 | 已执行 | 新增 [v0.2.29 发行说明](releases/v0.2.29.md)；2026-12-03 用 v0.2.29 二进制重拍 `docs/assets/` 下 7 张截图（后台导航出现邮件组、应用日志、备份历史、域名管理员、过滤规则、证书），README 与 `docs/deploy/README.md` 标注同步改为 v0.2.29 |

v0.2.20、v0.2.21、v0.2.22 的发行说明当时由同一份文件改名产生，没有留下独立记录；对应说明已在 `docs/releases/` 补齐（v0.2.22 仍保留当时的正文）。

两项演练可以在 GitHub Actions 上重跑，不需要本机 Docker 或 systemd：

```bash
gh workflow run drill.yaml -f from=v0.2.24 -f to=main -f tag=v0.2.25
```

`upgrade-drill` 作业覆盖数据库升级、备份和回滚（SQLite 与 MySQL 8.4 各一份），`tag-install` 作业覆盖按标签安装 systemd 包并校验 Compose 包。公网部署检查没有自动化路径，必须在真实主机上人工完成。

v0.2.25 及更早的 systemd 包早于 `ops/install-compose-maintenance.sh`，因此不含该脚本；v0.2.26 起随包分发，可在标签包内直接执行。

后续版本在发布时追加同格式的表格。发布工作流在缺少 `docs/releases/vX.Y.Z.md` 时会自动生成说明（`--generate-notes`），但清单仍要求人工确认说明内容对应该版本。
