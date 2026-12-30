# Windows → WSL2 → VM

## WSL 開發

Linux 工作副本放在 WSL filesystem，例如 `~/src/gocontainer`；Windows 上的編輯來源目前位於 `D:\class\side project\golang docker practice`。

首次複製（不複製已生成的工具與素材）：

```sh
mkdir -p ~/src/gocontainer
tar -C '/mnt/d/class/side project/golang docker practice' \
  --exclude=.tools --exclude=.cache --exclude=bin --exclude=artifacts \
  --exclude=testdata/rootfs --exclude=__pycache__ -cf - . \
  | tar -C ~/src/gocontainer -xf -
cd ~/src/gocontainer
make setup
make build check rootfs
```

之後從 Windows 更新來源時重跑複製即可；若有移除檔案，需手動確認 Linux 副本同步刪除，或改用 Git checkout。驗收前比較兩端來源，避免測到舊檔。

優先用一般 Linux 使用者 build/check；若 WSL 預設登入 root，另用一般使用者或以降權測試驗證。Root-only integration 仍需要特權。不要將生成 rootfs 複製回 NTFS 作為 Linux 驗收素材。

## VM SSH

使用 `ssh rayui@192.168.67.144`，需要已設定的 SSH key；接受 host fingerprint 與 SSH 使用者認證是不同步驟。私鑰不放進專案、tar 或 evidence。

可將明確列出的原始碼打包後，使用 `scp` 上傳到 `~/gocontainer-m0`，在 VM 一般使用者環境執行：

```sh
cd ~/gocontainer-m0
make setup
make build check rootfs
sudo bash scripts/provision-cgroup.sh
make smoke CGROUP_PARENT=/sys/fs/cgroup/system.slice/gocontainer-lab.service/lab
```

互動式開發可先 `sudo -v`，再在同一終端執行 smoke。自動 SSH 驗收需要非互動 sudo 授權；其他終端的 sudo 授權不作為這次連線已可用的假設。權限不足時先完成一般使用者 build/check，特權項保留待驗收。

M0 不自動升級 VM 的其他系統套件，也不修改 SSH 設定。

## 固定工具與網路

`make setup` 需要 HTTPS；`make smoke` 在工具與素材準備好後不下載依賴。Make 強制使用專案 `.tools/go`、`GOTOOLCHAIN=local`、`CGO_ENABLED=0` 與專案 cache。無外部 Go modules，因此目前沒有 `go.sum`。

Windows 需要同版本 Go toolchain 才能直接 `go test ./...`；也可在 WSL 以固定工具鏈交叉編譯 Windows test binaries，再回 Windows 執行，驗證平台拒絕邏輯。Linux 工具下載、rootfs 建置與特權驗收仍在 WSL／VM 執行。其他架構只做編譯檢查，runtime doctor 明確拒絕。

## 常用命令

```sh
make build
make check
make rootfs
make integration CGROUP_PARENT=/sys/fs/cgroup/system.slice/gocontainer-lab.service/lab
make integration-m1
make integration-m2
make integration-m3
make integration-m4
make smoke CGROUP_PARENT=/sys/fs/cgroup/system.slice/gocontainer-lab.service/lab
```

`check` 包含 gofmt 檢查、go vet、Go tests 與素材負案例／重建測試，需要先 `make setup`。`rootfs` 重建生成素材；smoke 只驗證已準備好的素材，不以 skip 代替失敗。Integration 應單獨執行，避免同時探測 host 的其他作業影響 mount 基線比較。

## M1 開發與故障注入

`make integration` 依序包含 M0–M4，只有 M0 需要 cgroup parent。M1–M3 使用帶 `integration` build tag 的測試 binary，production binary 不包含測試 harness 或 security spike。M4 全程使用公開 CLI。

`internal/bootstrap/integration_linux_test.go` 的 TestMain 供測試 child、payload 與 parent-death harness 使用。測試可在 READY 握手暫停 parent，以確認 marker 尚未建立；可以注入 setup 錯誤、錯版／錯序／超長／截斷訊息、ready／exec stall、EXECING 後 exit 0。沒有公開的故障 flags，也不繼承 host 的測試環境變數來改變 production 行為。

M1／M2 的直接 exec 回歸在 kernel exec 停點檢查 FD allowlist，只允許 0／1／2；payload Go runtime 啟動後可能自行開啟其他 FD，不能把其執行後 inventory 直接當成繼承洩漏。Parent-death 測試只在 host 測試程序設定 subreaper，以確定回收被殺 monitor 的 orphan init；production 的 PID namespace init 自身已負責 M3 orphan reaping，不需要 host subreaper。

執行 trusted payload 的例子見 README。M1 exec tracing 要求 host 允許 parent trace 自己的 child；若政策拒絕，會在 START 前回報錯誤，不改用較弱的成功判斷。

上述為歷史 M1 直接 exec 機制。M3 公開 CLI 的 exec tracer 改為 namespace init，使用 TRACEME exec trap；`direct_integration_linux_test.go` 僅保留舊 M1／M2 回歸，production 不包含直接 exec parent。

## M2 rootfs 測試

公開 CLI 從 M2 起必須有 rootfs，舊的無 rootfs run 例子只適用於歷史 M1。M1 的純機制回歸仍由 integration-only child hooks 明確允許 host-root 實驗路徑；production child 沒有這個入口。M1／M2 的公開 CLI 測試都用獨立 BusyBox fixture 副本。

`m2_integration_linux_test.go` 以 static Go test helper 與 BusyBox 建立專用 rootfs，檢查 proc PID 視圖、host marker／cwd／oldroot／directory FD、device nodes、tmpfs、loopback 與無外部網路。使用 test-only rootfs stage hook 在 workspace／bind／proc／tmp／dev／pivot／oldroot-detach 七個位置注入失敗；另測 rootfs pathname 替換、flock 衝突、parent 死亡與二十輪循環。

Parent 不建立 host 暫存掛載目錄；child 在自己的 mount namespace 將 `/tmp` overmount 成私有 workspace。Source 先在 child 重新開啟並核對 inode，故 rootfs 放在 host `/tmp` 也可使用。這個 workspace 與供 payload 使用的 `/tmp` 是不同 tmpfs，pivot 後 workspace 隨 oldroot detach 消失。

## M3 init、signals 與 logs

`make integration-m3` 執行 `TestM3` 與公開 CLI 案例。包括 process group forwarding、main 仍活著時 orphan 回收、setsid worker 的 timeout／main exit 清理、monitor SIGKILL、FD 200、START barrier、context cancellation、exec 前 exit 0、log 失敗及既有檔案保護。兩個 stream 各輸出 32 MiB，分別測正常、無人讀取與 reader 已中斷的 foreground sink；檢查 bounded logs、截斷記號與 caller 的 FD flags 未被改動。

Go helper 的 main／workers 都在專用 rootfs 內執行，測試同步使用 ready markers、signal handlers 與有 deadline 的輪詢。`m3.py` 另對公開 CLI 本身送 HUP 後再送 TERM／INT，確認 CLI 沒把 signals 全折成 context cancel。測試來源 SHA-256 與原始輸出保存於 report；最終記錄見 [M3 evidence](milestones/m3-evidence.md)。

## M4 跨命令驗收

更新 Linux 副本時要一併複製 `examples/`，設定測試會讀取範例。先建置 rootfs，再執行 `make integration-m4`。測試使用隨機 ID、獨立 rootfs 副本、每個命令的 timeout 與外層 180 秒 watchdog。案例會實際停止測試容器的 monitor 或 init，並驗證退出紀錄、身分及清理。查看 [M4 實測](milestones/m4-evidence.md)。

WSL 安裝 gcc 時，可另執行 `CGO_ENABLED=1 .tools/go/bin/go test -race ./internal/lifecycle ./internal/bootstrap`。這只對單元測試啟用 race detector，正式執行檔維持 CGO_ENABLED=0。
