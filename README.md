# gocontainer

以 Go 實作 Linux container runtime 的學習專案。M0–M4 已完成 WSL 與 VM 驗收。具名容器有獨立 monitor，可從不同 CLI 啟動、查詢、停止及刪除。

開發使用 WSL2，正式驗收使用專用 Ubuntu Linux amd64 VM。完整規劃見 [主規格](go_container_runtime_spec_v0.1.md)、[M0](milestone_zero_spec.md)、[M1](milestone_one_spec.md)、[M2](milestone_two_spec.md)、[M3](milestone_three_spec.md) 與 [M4](milestone_four_spec.md)。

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

測試報告存於 `artifacts/m0-*` 至 `artifacts/m4-*`，完整 smoke 輸出另存 `.log`。實測結論見 [M0](docs/milestones/m0-evidence.md)、[M1](docs/milestones/m1-evidence.md)、[M2](docs/milestones/m2-evidence.md)、[M3](docs/milestones/m3-evidence.md)、[M4](docs/milestones/m4-evidence.md)。

## 用不同 CLI 管理同一個容器

在 Linux 工作副本內完成上方建置後，使用 [BusyBox 設定](examples/busybox.json)。`create` 會先準備環境並保留 PID 1，直到 `start` 才執行 shell。範例會印出 hello，等待十秒，再退出 7。

```sh
sudo ./bin/gocontainer create demo --config examples/busybox.json
sudo ./bin/gocontainer state demo
sudo ./bin/gocontainer start demo
sudo ./bin/gocontainer ps
sudo ./bin/gocontainer wait demo
echo "$?"  # 7
sudo ./bin/gocontainer logs demo
sudo ./bin/gocontainer delete demo
```

執行期間可從另一個終端用 `sudo ./bin/gocontainer kill demo TERM` 單次送出訊號，或用 `sudo ./bin/gocontainer stop demo --timeout 3s` 要求停止並在逾時後終止整棵程序樹。執行中的容器必須先停止，或明確指定 `delete demo --force`。已停止的容器可重複 stop。重複 delete、重新 start 已停止的容器都回 125。

具名 `run` 會接上 stdin pipe、輸出和退出碼。省略 `--rm` 時會保存記錄與 logs，直到 delete。以下範例會自動清理。

```sh
echo hello | sudo ./bin/gocontainer run demo --rm --rootfs testdata/rootfs -- /bin/cat
make integration-m4
```

設定中的相對 rootfs 以設定檔所在目錄為準。CLI 的 `--rootfs` 以目前工作目錄為準。具名容器使用 `/run/gocontainer/<id>` 和 `/var/lib/gocontainer/<id>`，stdout 與 stderr 各預設保存前 1 MiB。若 monitor 消失又找不到退出紀錄，state 顯示 unknown，wait 回 125。詳見 [M4 設計](docs/adr/0004-lifecycle.md)。

## 不帶 ID 的前景 run（沿用 M3）

```sh
sudo ./bin/gocontainer run --rootfs ./testdata/rootfs --hostname demo -- /bin/echo hello
sudo ./bin/gocontainer run --rootfs ./testdata/rootfs -- /bin/sh -c 'ps; hostname; exit 7'
sudo ./bin/gocontainer run --rootfs ./testdata/rootfs \
  --stop-timeout 3s --log-dir /tmp/demo-logs --log-limit 1048576 \
  -- /bin/echo hello
make integration-m3
```

`--rootfs` 在 M2 起必填，可使用相對路徑；其中 proc／dev／tmp 必須已是實體目錄，固定 BusyBox fixture 已符合條件。指令必須是容器內絕對路徑，使用 `--` 分隔 runtime flags 與 payload argv，不經 host shell 展開。Hostname 使用單一 1–63 字元 ASCII label，允許英文字母、數字及中間的 hyphen。預設 hostname 是 `gocontainer`。

每次 run 使用專用 rootfs；同一 rootfs 同時執行會被 flock 拒絕，結束後可重用。Runtime 不刪除 rootfs 或回復 payload 寫入。Proc、dev、tmp 掛載及 workspace 都只存在 child namespace，退出／setup 失敗／parent 死亡時由 kernel 收斂。

Smoke 嚴格驗證 `testdata/rootfs` 的固定 manifest。要實驗持久檔案寫入，先複製成另一份專用 rootfs；素材工具會拒絕覆寫已改動的 fixture，保留其內容供檢視。

`--setup-timeout` 預設 5 秒，涵蓋 bootstrap 到 payload exec 確認，不限制正常執行時間。Stdin 為 `/dev/null`，cwd 為 `/`，payload env 僅有 `PATH=/usr/bin:/bin`。正常退出碼原樣傳回，找不到／無法執行指令為 127／126，runtime 錯誤為 125，輸入錯誤為 2；signal 終止使用 128+signal。

M3 的 PID 1 以標準庫 exec-error pipe 與短暫 ptrace exec trap 確認 payload 成功，再 detach 並回報 RUNNING。Ptrace 政策拒絕會回報失敗；被 trace 的 exec 有 setuid/file capability 語意限制。沿革見 [ADR 0001](docs/adr/0001-bootstrap-and-exec.md)、[ADR 0002](docs/adr/0002-rootfs-and-mount-boundaries.md) 與 [ADR 0003](docs/adr/0003-init-signals-and-output.md)。

Ctrl-C／SIGINT、SIGTERM、SIGQUIT 轉送至 workload process group，預設等 3 秒；逾時殺 namespace PID 1，由 kernel 終止整棵 tree。SIGHUP 只轉送。Main 結束後 init 會終止剩餘 descendants 並回收；main 活著時也回收 adopted orphan。啟動尚未完成時中止視為 setup 失敗。

stdout／stderr 各保留並轉送最多 1 MiB prefix，超過後加截斷記號並繼續 drain。可用 `--log-limit` 調整至 1–64 MiB；`--log-dir` 必須尚不存在，結束時保存 `stdout.log`／`stderr.log`。Foreground pipe／terminal 為 best effort：讀者過慢或斷線會停止該 stream 的轉送，避免拖住 workload；要保留完整 bounded prefix，請指定 log-dir。不指定時退出後不保留 logs；monitor SIGKILL 時不保證尚未落盤的輸出。

## 操作文件

- [WSL 與 VM 開發流程](docs/development.md)
- [環境設定、cgroup ownership 與移除方式](docs/environment.md)
- [M0 設計與失敗邊界](docs/adr/0000-environment-probes.md)

Init 是 namespace PID 1，payload 是其獨立 process group 的 child。兩者目前仍為 rootful，尚未套用 workload cgroup、UID/GID／capability／NNP／seccomp 策略，只執行可信實驗指令。
