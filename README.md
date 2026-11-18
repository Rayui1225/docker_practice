# gocontainer

以 Go 實作 Linux container runtime 的學習專案。M0 已完成並在 WSL2 與專用 Linux VM 通過驗收：固定工具鏈、BusyBox 測試素材、環境 doctor 與可重現測試流程。尚未實作 `run` 或容器隔離執行功能。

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

測試報告存於 `artifacts/m0-<UTC timestamp>/`，包含 doctor JSON、測試結果、工具版本與 mount/cgroup 基線。可分享的實測結論見 [M0 evidence](docs/milestones/m0-evidence.md)。

## 操作文件

- [WSL 與 VM 開發流程](docs/development.md)
- [環境設定、cgroup ownership 與移除方式](docs/environment.md)
- [M0 設計與失敗邊界](docs/adr/0000-environment-probes.md)

本階段只執行專案自己的有界探測，不提供執行不可信程式的 sandbox。Rootfs 尚未被 runtime 掛載；namespace 探測也不等於完成 rootfs、安全策略、network 或 cgroup workload 管理。
