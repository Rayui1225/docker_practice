# gocontainer

以 Go 實作 Linux container runtime 的學習專案。M0、M1 已完成 WSL2 與專用 Linux VM 驗收。M1 提供 foreground `run`、PID／UTS／mount／IPC namespaces、ready/start barrier 與有 kernel exec 證據的啟動流程。驗收紀錄見下方 evidence。

開發使用 WSL2；正式環境驗收使用專用 Ubuntu Linux amd64 VM。完整規劃見 [主規格](go_container_runtime_spec_v0.1.md)、[M0 spec](milestone_zero_spec.md) 與保留的 [M1 spec](milestone_one_spec.md)。

## 從全新 Ubuntu 到 smoke

以下命令在 WSL Ubuntu 或專用 VM 的 Linux filesystem 工作副本內執行。不要在 Windows 掛載目錄生成 rootfs。

```sh
sudo apt-get update
sudo apt-get install -y ca-certificates curl make python3 sudo util-linux tar
make setup
make build check rootfs
sudo bash scripts/provision-cgroup.sh
make smoke CGROUP_PARENT=/sys/fs/cgroup/system.slice/gocontainer-lab.service/lab
```

`make setup` 將固定的 Go 1.27.3 與 BusyBox 1.35.0 下載到本專案，先驗證 SHA-256，再啟用；不取代系統 Go。所有正式值在 [toolchain.lock.json](toolchain.lock.json)。Python 需要 3.12 或更新。Build 與 check 用一般使用者執行；smoke 的 integration 步驟使用 `sudo -n`，需已有可用的 sudo 授權。

```sh
sudo ./bin/gocontainer doctor --scope bootstrap
sudo ./bin/gocontainer doctor --scope core \
  --cgroup-parent /sys/fs/cgroup/system.slice/gocontainer-lab.service/lab \
  --format json
```

Bootstrap 只驗證 M1 前置能力；完整 core scope 另外檢查 kernel 基線與 cgroup v2。Root 身分不代表能力已具備，doctor 會在短命 child／leaf 實際驗證。檢查失敗會回傳 125；參數錯誤回傳 2。

測試報告存於 `artifacts/m0-<UTC timestamp>/` 與 `artifacts/m1-<UTC timestamp>/`，完整 smoke 輸出另存 `.log`。實測結論見 [M0 evidence](docs/milestones/m0-evidence.md) 與 [M1 evidence](docs/milestones/m1-evidence.md)。

## 執行 M1 payload

```sh
sudo ./bin/gocontainer run --hostname m1-demo -- /bin/echo hello
sudo ./bin/gocontainer run -- /bin/sh -c 'exit 7'
make integration-m1
```

指令必須是絕對路徑，使用 `--` 分隔 runtime flags 與 payload argv，不經 host shell 展開。Hostname 使用單一 1–63 字元 ASCII label，允許英文字母、數字及中間的 hyphen。預設 hostname 是 `gocontainer`。

`--setup-timeout` 預設 5 秒，涵蓋 bootstrap 到 kernel exec 事件，不限制 payload 的正常執行時間。Stdin 為 `/dev/null`，stdout／stderr 直接輸出，cwd 為 `/`，payload env 僅有 `PATH=/usr/bin:/bin`。正常退出碼原樣傳回，找不到／無法執行指令為 127／126，bootstrap 錯誤為 125，輸入錯誤為 2。

M1 以短暫 ptrace exec tracking 確認真正 exec；host 政策若拒絕 trace，會在 START 前失敗。Kernel exec event 後即 detach。被 trace 的 exec 有 setuid/file capability 語意限制，詳見 [ADR 0001](docs/adr/0001-bootstrap-and-exec.md)。

## 操作文件

- [WSL 與 VM 開發流程](docs/development.md)
- [環境設定、cgroup ownership 與移除方式](docs/environment.md)
- [M0 設計與失敗邊界](docs/adr/0000-environment-probes.md)

M1 payload 是 namespace PID 1，仍共用 host filesystem 與 network，尚未套用 workload cgroup、UID/GID／capability／NNP／seccomp 策略。只執行可信實驗指令；rootfs 掛載、完整 init／signal forwarding／orphan reaper 分別留給後續 milestone。Ctrl-C／SIGTERM 會取消 CLI 並終止其 child，回 runtime 錯誤；它們尚無 M3 的 workload signal forwarding 語意。
