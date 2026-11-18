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
make smoke CGROUP_PARENT=/sys/fs/cgroup/system.slice/gocontainer-lab.service/lab
```

`check` 包含 gofmt 檢查、go vet、Go tests 與素材負案例／重建測試，需要先 `make setup`。`rootfs` 重建生成素材；smoke 只驗證已準備好的素材，不以 skip 代替失敗。Integration 應單獨執行，避免同時探測 host 的其他作業影響 mount 基線比較。
