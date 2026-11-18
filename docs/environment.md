# 固定環境與資源 ownership

## 工具來源

版本與 SHA-256 統一存於 `toolchain.lock.json`：

- Go 1.27.3 linux/amd64，版本與 digest 核對 [官方下載 JSON](https://go.dev/dl/?mode=json)。
- Static BusyBox 1.35.0 linux/amd64，取自 [BusyBox 官方 binary 目錄](https://www.busybox.net/downloads/binaries/1.35.0-x86_64-linux-musl/)，本次下載計算 SHA-256，並另驗證 ELF 架構、無 dynamic/interpreter headers、版本與 applet 可執行性。這個 digest 是本專案固定的下載內容識別，不宣稱有額外的上游簽章驗證。

第一次下載會放入隨機 staging，內容 hash 通過才改名為 cache entry。後續使用 cache 仍重新驗證 hash。Go 解包使用 Python tar data filter，工具安裝在 `.tools/go`。已存在其他版本時明確失敗，交由開發者先移走舊工具。

Rootfs 先在同 filesystem staging 建立、驗證，再發布到 `testdata/rootfs`。替換前驗證既有目錄是有效專案素材；更新期間舊版本暫存 `.previous`，發布失敗時恢復。意外斷電留下 `.previous` 時停止並要求檢視，不自動刪除。生成 rootfs 不持有 host mount 或 device nodes。

## Systemd 專用 cgroup

```sh
sudo bash scripts/provision-cgroup.sh
```

腳本只建立有專案標記的 `gocontainer-lab.service` 並明確 enable/start，不覆寫無標記的既有同名 service。Systemd 透過 `Delegate=cpu memory pids` 管理邊界，service 將自己的 keeper process 移到子群組，再在委派範圍內啟用 controllers。

```text
/sys/fs/cgroup/system.slice/gocontainer-lab.service/
├── keeper/   service 自己的 sleep process
└── lab/      空的 project parent，cpu/memory/pids 已對子群組啟用
    └── gocontainer-probe-<random>/   doctor 短命 leaf
```

這避開 non-root cgroup 的 no-internal-process 約束。Keeper 不承受探測 leaf 的 limits。Provisioning 目前只支援此 Ubuntu/systemd 佈局；其他佈局要提供等價的明確委派 parent，doctor 不自行猜路徑或接管群組。

Doctor 不更改 parent 的 controllers，不移動 shell 或自身，只將本次啟動並持有 wait 權的 helper 移入 leaf。Leaf 設定 `cpu.max=100000 100000`、`memory.max=268435456`、`pids.max=64`，並讀回確認；swap 支援時設 `memory.swap.max=0`。這驗證管理能力，不宣稱測過 CPU throttling／OOM／fork 上限行為。

缺少 controller：重新檢查 provisioning、VM kernel 與 systemd 委派；不要在 doctor 裡靜默啟用。唯讀／權限錯誤：回報確切 parent，修正該專案的委派設定。`memory.swap.max` 缺少時明示不支援，其他 M0 項可繼續；後續要求 swap 限制時必須拒絕無法實現的設定。

## 移除

確認無測試正在執行，再執行：

```sh
sudo bash scripts/provision-cgroup.sh --remove
```

腳本驗證 ownership 標記後停用、停止並移除該 service；其 cgroup 交由 systemd 收斂，不手動清理任意階層。不要在這個專用測試 service 放其他工作。

專案本地的 `.tools`、`.cache`、`bin`、生成的 `testdata/rootfs` 及 `artifacts` 可於確認路徑後手動移除；它們不包含使用者傳入的 rootfs，M0 也不提供廣域 recursive-clean 命令。

## 基線與報告

Core baseline 是 Linux amd64、root、kernel >=6.8、cgroup v2 unified hierarchy 與可用的 cpu/memory/pids。WSL2 與 VM 分開保存結果，不以 WSL 通過替代 VM 證據。Doctor 不把「檔案存在」當作能力已驗證。

環境探測同時比較 hostname、namespace identities 與 mountinfo；外部作業同期改變 host mount table 時會保守失敗，應於環境安靜時重測。
