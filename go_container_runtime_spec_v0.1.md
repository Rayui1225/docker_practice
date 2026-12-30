# Go Linux Container Runtime — 初版規格 v0.1

日期：2026-10-28（Asia/Taipei）  
暫定專案名稱／CLI：gocontainer  
文件狀態：v0.1 整體仍為規劃。M0–M4 已實作並通過 WSL／VM 驗收，見 [M0](docs/milestones/m0-evidence.md)、[M1](docs/milestones/m1-evidence.md)、[M2](docs/milestones/m2-evidence.md)、[M3](docs/milestones/m3-evidence.md)、[M4](docs/milestones/m4-evidence.md)。M5 起尚未實作。版本號描述規劃的交付階段。
定位：以 Go 實作 Linux container runtime，逐步擴充成可執行簡單服務的 mini container engine。

## 1. 專案目標與完成界線

透過實作理解 Linux 如何組合 process、namespace、mount、cgroup 與權限，並建立可測試的容器生命週期。深度以能說明機制、實驗失敗情境、設計模組契約為準，不限制行數。

核心版完成條件：在指定 Linux VM，以本地 rootfs 啟動隔離 workload；能跨 CLI invocation 管理容器；限制 CPU／memory／pids；正確處理 signals、退出與資源清理；具權限限制及失敗路徑測試。

完整作品版完成條件：核心版加上 OverlayFS、單機 bridge networking、受限 registry pull，展示兩個容器間的 HTTP 通訊。這是較接近「從 boot 到 userspace」完整流程的長期專案終點。

### 1.1 分版範圍

| 階段 | 必做內容 | 達成後的成果 |
| --- | --- | --- |
| v0.1 Core runtime | M0–M7：本地 rootfs、隔離、監督程序、生命週期、cgroup v2、權限、失敗恢復 | 可管理、可驗收的 container runtime |
| v0.2 Filesystem & networking | M8–M9：OverlayFS、bind mounts、bridge/veth、IPAM、固定 TCP port mapping | 單機多容器服務 |
| v0.3 Image & interoperability | M10–M11：受限 image pull、OCI runtime bundle 子集 | 從 image 到執行與清理的完整流程 |
| v0.4 選修 | M12：rootless、exec、PTY；各自獨立完成 | 挑選有興趣的深入方向 |

v0.1 刻意不含 registry、Dockerfile build、rootless、既有容器 exec、TTY、網路連外。v0.3 不承諾完整 OCI compliance，不承諾取代 runc。全程不做 Kubernetes CRI、跨主機網路、Compose、checkpoint/restore、GUI、外掛系統、多使用者服務或 production sandbox。

## 2. 他人如何定義 scope

以下為 2026-10-28 閱讀作者 README／文章及部分程式後的整理。功能列表示作者宣告或教材涵蓋範圍，不代表本次已實測其正確性、安全性或相容性。

| 專案／教材 | 宣告或展示的範圍 | 刻意限制與參考價值 |
| --- | --- | --- |
| Liz Rice containers-from-scratch（Go） | 單檔 re-exec、PID/UTS/mount namespaces、chroot、proc、pids cgroup | 原始碼有固定 rootfs 路徑及 v1 cgroup 佈局；當作 M1 的 bootstrap 實驗，不當作架構終點 |
| xianlubird/mydocker《自己动手写 Docker》（Go） | namespaces、cgroups、union filesystem、volume、背景執行、ps/logs/stop/rm/exec、image 打包、bridge/IPAM、服務 demo | 書的章節結構很接近完整學習專案；AUFS 和舊 cgroup 實作需改為此規格的 OverlayFS／v2 |
| johnyrose/minict（Go） | image pull、OCI image、基本 lifecycle、檔案式 state；Cmd/Entrypoint、env、hostname、部分 mounts | 明確排除獨立 network namespace；其他 OCI 設定未完整支援。README 說使用 umoci 解包，pull 受 skopeo 啟發。適合研究「哪些部分借助現成工具」 |
| hwang-fu/minicontainer（Go） | README 列出 namespaces、cgroup v2、OverlayFS、bridge/veth/IPAM/NAT、pull、lifecycle、PTY | 功能範圍接近本規格的完整作品版，可對照模組拆分；README 功能表不是安全驗證，亦不應照抄其平台概括 |
| aayushkdev/crate（Go） | daemonless、磁碟 state、rootful/rootless、registry pull、logs/exec、private networking、port publish | README 把 cgroups、security hardening、完整 OCI compliance 列為未來目標；exec 依賴 nsenter，rootless networking 依賴 pasta。顯示功能多不等於資源隔離完整 |
| nixpig build-a-runtime 系列（Go） | CLI、bundle/state、init IPC、hooks、kill、OCI 測試、鎖與 atomic state、namespaces | 作者目標是與 runc 生態整合；系列曾中斷後恢復。把遠期目標與已刊出內容分開看，適合查 lifecycle 與 state 設計 |

本案取捨：借用 mydocker 的逐章節實作方式、Minict 的明確 scope 邊界、nixpig 的 lifecycle/state 深度；把資源限制與 failure handling 放在 registry 之前。

## 3. 執行環境與依賴政策

### 3.1 唯一承諾的第一個驗收環境

- Linux amd64 VM，建議 Ubuntu 24.04 LTS；使用 kernel 6.8 或更新且通過 doctor 的環境。這是專案測試基線，並非所有功能的理論最低版本。
- rootful 執行；cgroup v2 unified hierarchy，cpu、memory、pids controllers 可用。
- 在專用 VM 中提供專案專用 cgroup subtree；若 systemd 管理階層，由 provisioning 建立可管理／委派的 subtree。runtime 不直接接管任意 systemd 管理的群組。
- 固定一個仍受維護的 Go stable toolchain patch 版本，寫入 CI 與開發文件；第一步不追求多版本支援。
- rootfs：同架構 static BusyBox 與少量固定測試 helper；版本、來源和 SHA-256 固定。核心驗收不依賴下載 registry。
- 開發可從 Windows/macOS cross-compile；驗收只在 Linux VM。WSL2 可當探索環境，第一版不列入保證矩陣。
- doctor 必須檢查 euid、架構、kernel、namespace 支援、cgroup2 filesystem、controller／subtree 權限；v0.2 再檢查 OverlayFS、網路工具與防火牆 backend。

### 3.2 允許借用什麼

- 核心：Go stdlib、golang.org/x/sys/unix；process 啟動用 os/exec 與 syscall.SysProcAttr。
- CLI 可先用 flag；避免為了 command framework 延遲第一個里程碑。
- 後期可用 netlink library、PTY library、OCI spec types、seccomp binding；新增時寫下借用的層次與取捨。
- 不透過 Docker／containerd／runc／libcontainer 執行自己的 workload；它們只作為行為、程式碼與測試參考。
- v0.2 可用 ip／iptables 等外部工具作為第一版 network backend，使用 argv 呼叫，禁止拼接 shell 字串；自己負責 IPAM、命名、流程、錯誤與清理。直接 netlink 可再替換。
- v0.4 exec 的第一個選項是明確標示的 nsenter helper；不把外部工具的工作宣稱為自己的 syscall 實作。
- 每個版本列出 runtime dependencies；純 Go 與無外部依賴不是優先於正確性的硬限制。

## 4. 可觀察行為與 CLI 契約

以下為目標介面，不代表命令已存在。v0.1 使用自己的 versioned config schema；不把它稱為 OCI config.json。

~~~sh
sudo ./gocontainer doctor
sudo ./gocontainer create demo --config ./examples/busybox.json
sudo ./gocontainer state demo
sudo ./gocontainer start demo
sudo ./gocontainer logs demo
sudo ./gocontainer wait demo
sudo ./gocontainer stop demo --timeout 3s
sudo ./gocontainer delete demo
~~~

便捷介面：

~~~sh
sudo ./gocontainer run demo --rootfs ./testdata/rootfs \
  --memory 64MiB --cpus 0.5 --pids-limit 32 \
  -- /bin/sh -c 'echo hello; exit 7'
~~~

- run = create + start + attach pipes + wait，foreground 回傳 payload exit code；不自動 delete，除非 --rm。
- create 返回時：環境已建立，init/supervisor 已就緒，workload 尚未執行。不是只寫一份 JSON。
- start 返回時：取得 payload exec 成功證據；不能在只收到「準備呼叫 exec」訊息時就回報 running。
- 每個 container 有獨立 host-side monitor，持有 wait、logs 和資源帳本。CLI 結束後 monitor 繼續工作；沒有單一全域 daemon。
- create/start 與 run 的 stdin 行為須明確：v0.1 create/start 用 /dev/null，run 轉接 stdin pipes。無 PTY；terminal job control 不在承諾內。
- logs 輸出已保存的 stdout/stderr；v0.1 可分檔、不承諾跨 stream 的精確全序。明訂大小上限與截斷記號；記錄失敗不得讓 pipe 堵住。
- stop 先向 workload 轉送 SIGTERM，預設等 3 秒，之後終止整個 container cgroup；不是只殺第一個 PID。
- kill 發指定 signal；目標身份須經驗證，不以 state 裡舊 PID 盲目操作。
- wait 透過 monitor／退出記錄取得 exit code；非父程序不能任意 waitpid。monitor 遺失且無退出記錄時回報 unknown，不虛構 0。
- delete 預設拒絕 running；--force 先終止整棵 process tree，再清理。
- start 不接受 stopped container；重跑用 delete 後重新 create，暫不提供 restart 語意。
- CLI 自身錯誤用固定錯誤分類；126/127 保留給 payload 無法執行／找不到；signal 導致退出採 128+signal 並在 state 保存 signal 欄位。

### 4.1 Config 初稿

~~~json
{
  "schemaVersion": 1,
  "rootfs": "/absolute/path/to/rootfs",
  "process": {
    "args": ["/bin/sh", "-c", "echo hello; sleep 10"],
    "env": ["PATH=/bin:/usr/bin"],
    "cwd": "/",
    "uid": 65534,
    "gid": 65534
  },
  "hostname": "demo",
  "network": { "mode": "none" },
  "resources": {
    "memoryMaxBytes": 67108864,
    "memorySwapMaxBytes": 0,
    "cpuQuotaMicros": 50000,
    "cpuPeriodMicros": 100000,
    "pidsMax": 32
  },
  "security": {
    "noNewPrivileges": true,
    "capabilities": [],
    "seccompProfile": "baseline-amd64"
  }
}
~~~

- 以上為 v0.1 最終目標；前期 milestone 可暫不支援 security，但不得作為完成版發布。
- args 不經 host shell；若要 shell，必須顯式使用容器內的 /bin/sh -c。
- env 完整指定，不繼承 host tokens、代理與 PATH。cwd 必須在容器 root 下。
- memory、CPU、pids 可省略表示未設上限；設定後若無法生效必須失敗，禁止靜默降級。
- pidsMax 包含 init、supervisor 的執行緒／tasks，不只 payload 的程序數。
- v0.1 default UID/GID 65534；允許明確選 uid 0 以做機制實驗，但仍套用空 capabilities、NNP 與 baseline filter。
- 不支援的欄位／namespace／profile 明確報錯；避免「讀進來但忽略」造成誤解。
- create 時複製並保存有效設定；後續編輯原 config 不影響已 created container。

## 5. 程序模型與啟動順序

程序角色：

1. CLI：驗證輸入、向 monitor 發送命令與取得結果。
2. Host monitor：每容器一個；持有子程序、pidfd、IPC、logs、資源帳本與退出狀態。
3. Container init：namespace 內 PID 1；啟動並監督 payload、轉送 signals、回收孤兒。
4. Payload：使用者程式，不必自身正確實作 PID 1 職責。

先用 re-exec /proc/self/exe 建立專用 bootstrap 路徑。新增 namespace 優先透過 SysProcAttr 在 child 啟動前設定；不得在通用 host process 中臨時切換 mount/user namespace。

啟動協定需以明確訊息與 timeout 驗證：

1. 解析／驗證 config、鎖住 ID、記錄 creating。
2. 準備 rootfs workspace 與 cgroup；開啟必要 IPC，設定不需傳遞的 FD 為 CLOEXEC。
3. 建立 namespace init；init 在 barrier 等待，不能提前跑 payload。
4. 將 init 加入 cgroup，確認限制生效；後續 v0.2 設定 veth。
5. init 將 mount propagation 設 private、建立 root mount、pivot_root、chdir("/")、卸載 oldroot；建立容器 /proc 和最小 /dev、/tmp。
6. 建立權限、credentials 與安全策略；傳回 ready，保存 created。
7. start 釋放啟動 barrier；用 exec-error pipe 或同等方案，讓 monitor 區分 exec 成功與失敗。
8. payload 結束後 init 回收子程序，monitor 記錄 exit code／signal／OOM 證據；完成必要 transient cleanup。
9. delete 移除該容器擁有的資源；必要時保留可診斷的 cleanup error。

父／子任一端提早退出、IPC 中斷、setup timeout 都視為失敗，須殺掉已建立的 child 並執行 rollback。不要把 arbitrary sleep 當同步機制。

### 5.1 Go 的實作限制

- Go runtime 有多個 OS threads；runtime.LockOSThread 並不能讓整個 process 變成單執行緒。
- 建立新 namespace 與加入既有 namespace 分開設計。尤其 mount/user namespace 的 setns 有額外限制，不能把 exec 實作成普通 goroutine 呼叫 setns 後 exec.Command。
- 不在多執行緒 Go process 用 raw fork/clone 後繼續任意 Go 程式。使用 Go 支援的 process creation 路徑；需要 pre-runtime bootstrap 時，獨立 ADR 評估小 helper／cgo。
- Capability 與 seccomp 涉及 thread／exec inheritance；必須驗證最終 payload 的 /proc 狀態和實際 syscall 結果，不能只驗證設定函式回傳 nil。
- init 回收 orphan 與 exec.Cmd.Wait 不得有競爭的兩組 wait loop；由單一 reaping owner 整合主 workload 與其他 children。
- 在 M1 就做技術 spike：re-exec、barrier、payload exec 證據、NNP/capability 套用方案；遇到 Go runtime 限制先完成 ADR，再擴 scope。

## 6. 狀態、儲存、並行與清理

狀態流程：creating → created → running → stopped → delete（移除記錄）。任意 setup 階段失敗 → stopped 並附 lastError、cleanupPending；若所有資源回滾成功，可只保留診斷記錄。

runtime state 放 /run/gocontainer/<id>/，包含鎖、有效 config、state.json、control socket。持久 logs／退出摘要／v0.2 filesystem workspace 放 /var/lib/gocontainer/。boot ID 存入 state；host reboot 後舊 runtime 記錄不視為仍在 running。

state 至少有：schemaVersion、ID、status、host init PID、process start time、boot ID、monitor identity、createdAt、startedAt、finishedAt、exitCode（nullable）、signal（nullable）、oomKilled、lastError、cleanupPending、ownedResources。

- IDs 僅接受受限字元與長度，拒絕 "/"、".." 和空白；同名 create 原子競爭，僅一個成功。
- 每容器 flock；共享 IPAM／network 另有鎖。state 使用同 filesystem temp file + rename 原子替換；持久資料定義 fsync 邊界。
- monitor 優先持有 pidfd；跨 invocation 使用 /proc start time + boot ID 及 monitor 回應辨識 PID reuse，必要時 pidfd_open 後重新確認；身份不確定時不得送 signal。
- 讀 state 時 reconcile process／monitor 現況；不能只相信 JSON status。
- 清理依賴資源帳本反向執行；只刪自己建立的 mount、cgroup、veth、firewall rule、workspace。
- cleanup 可重試、可重入。busy mount／無法刪 cgroup 必須保留錯誤與資源記錄；不能吞錯後宣稱清理成功。
- monitor 被 SIGKILL 的恢復由顯式 cleanup／下一次 state 操作觸發；無法還原的 exit code 標 unknown。恢復承諾是檢測與收斂，不承諾透明復活。
- v0.1 rootfs 採每容器專用目錄，拒絕並行共用可寫 rootfs。delete 不刪使用者傳入的 rootfs；v0.2 才讓多個容器共用 read-only lowerdir。

## 7. 里程碑與驗收

每個 milestone 必須交付：最小可執行版本、可重現驗收腳本、正／負案例、簡短原理筆記與實際輸出。未通過不得把 README 標 completed。

### M0 — 可重現 Linux 實驗環境

內容：VM provisioning、固定 toolchain／BusyBox checksums、doctor、unit／integration test 分流、單一 make smoke 入口。

驗收：全新 VM 可 build 並通過 doctor；缺少 controller、非 root、非 Linux、唯讀 cgroup subtree 皆有可理解錯誤。保存 kernel／Go／mount 與 cgroup 基線資訊。

### M1 — Re-exec 與 namespace bootstrap

內容：run/child 分工、IPC barrier、PID／UTS／mount／IPC namespaces、錯誤回傳。rootfs 尚可先用簡單實驗版本。

驗收：容器內 hostname 與 host 不同；host hostname 不變；比較 /proc/<pid>/ns inode；child 在釋放 barrier 前不會執行測試 payload；child setup 故障時 parent 不永久等待。

### M2 — Rootfs 與掛載邊界

內容：private propagation、bind mount、pivot_root、oldroot 卸載、容器 /proc、tmpfs /tmp 與最小 /dev。預設獨立 net namespace，僅 loopback，不提供外網。

驗收：ps 只見 namespace 內 process；host marker 無法從容器路徑讀取；oldroot／cwd／外洩 directory FD 不可用於回到 host；host mount table 無新 mount；退出後 namespace mount 消失。FD inventory 僅保留設計允許的項目。

### M3 — Init／signals／退出語意

內容：PID 1 supervisor、單一 reaper、process group forwarding、monitor、exec-error pipe、bounded logs。

驗收：exit 7 原樣返回；不存在／不可執行 binary 分別回 127／126；SIGTERM 正確傳到 workload；fork 後 parent 退出的 orphan 被回收；workload 故意不處理 SIGTERM 時 timeout 後整棵 tree 消失。大量 stdout 不造成死鎖。

### M4 — 跨命令生命週期與 state

內容：create/start/state/ps/wait/logs/kill/stop/delete、control socket、JSON state、鎖與原子更新。

驗收：create 後 test marker 尚不存在，start 才出現；CLI 離開後 payload 繼續；並行 start 只有一個成功；running delete 被拒；stopped start 被拒；重複 stop／delete 有文件化結果；PID identity 不符時拒絕 kill。

### M5 — Cgroup v2 資源管理

內容：專用 subtree、cpu.max、memory.max、memory.swap.max、pids.max、cgroup.procs、stats 與退出清理。正確處理 controller 啟用與 no-internal-process 約束；不把 monitor 放入受 workload 限制的 leaf。

驗收：
- memory helper 在有限時間內觸及上限，memory.events 的 oom_kill 等證據被記錄；不能只用 exit 137 推斷 OOM。
- 若測試環境支援 swap controller，設定 swap 0 並確認 memory.swap.max；不支援則 doctor 明示而非忽略。
- CPU-bound helper 在足夠觀測窗口下比未限流基線受限，並觀察 cpu.stat throttling；容許機器負載差異。
- 有界 fork helper 觸及 pids.max 後建立 tasks 失敗，pids.events 增加；測試具有 host watchdog。
- 釋放啟動 barrier 前，init 已位於正確 cgroup；其 descendants 繼承限制。
- workload 全部退出後 cgroup 可移除；controller 權限錯誤不啟動未受限制的 payload。

### M6 — 權限與 baseline seccomp

內容：預設非 root UID/GID、drop supplementary groups、空 capabilities（effective/permitted/inheritable/bounding/ambient）、no_new_privs；amd64 baseline seccomp filter。

baseline filter 是清楚列出的少量禁止 syscall／flags，先涵蓋 mount、ptrace、keyctl 及建立新 namespace 等選定案例；保留執行 Go／BusyBox helper 所需 syscalls。完整 policy 與 architecture check 需有測試；架構不符直接拒絕。這不是 production allowlist 或完整逃逸防禦。

驗收：payload /proc/self/status 的 UID/GID、Cap*、NoNewPrivs、Seccomp 與設定吻合；mount／ptrace 等測試因對應 filter 被拒；NNP 阻止 setuid 測試程式提升權限。filter 在環境 setup 後、payload 執行前套用。建立明確 case 區分 capability 拒絕和 seccomp 拒絕。

### M7 — 故障注入與核心版發行

內容：對各 acquisition 階段注入失敗、cleanupPending 恢復、重複執行壓力、並行操作；更新 architecture 與操作文件。

驗收：在取得 cgroup、namespace、rootfs、ready、exec 各點失敗後無活著的 payload／孤立 mount；monitor SIGKILL 後下一次 cleanup 能收斂；連續 50 次 create/start/stop/delete 後資源數回基線（logs 可按政策保留）；FD 數沒有隨次數持續增加。完成所有 v0.1 E2E。

### M8 — OverlayFS 與 bind mounts（v0.2）

內容：immutable lowerdir、每容器 upper/work/merged、唯讀／可寫 bind mount；所有 mount 在可控 namespace 中，避免 host propagation。

驗收：兩個容器共用 lowerdir，寫入互不污染；刪除檔案與 copy-up 行為正確；移除容器後 lowerdir checksum 不變；唯讀 bind 寫入失敗；拒絕 traversal、symlink escape 與非法 target。delete 只刪 owned upper/work，不刪 bind source。upper/work 同 filesystem 等前提由 doctor 檢查。

### M9 — 單機 container network（v0.2）

內容：none／bridge 模式、veth、單一 bridge、私有 CIDR、帶鎖 IPAM、路由、明確 DNS 設定、NAT；指定一個防火牆 backend；TCP 固定 port mapping，預設只 bind 127.0.0.1。IPv6、UDP、動態 port、多網路不做。

驗收：兩容器 HTTP 互通；none 模式無外網；bridge 模式依測試環境可連外與 DNS；localhost published port 正確；port collision 在啟動前報錯；平行 create 不重複分配 IP；delete 後 veth／IPAM lease／該容器 firewall rules 移除，其他規則不變。CIDR 衝突需明確拒絕。host forwarding 變更由 provisioning 顯式管理，不由 cleanup 盲目重設。

### M10 — 受限 OCI/Docker image pull（v0.3）

內容：單一 public registry（先 Docker Hub）、匿名 Bearer token flow、linux/amd64 選擇、受限 OCI/Docker schema2 manifest／index、gzip 與未壓縮 tar layer、SHA-256 content store、設定 Env／Entrypoint／Cmd／WorkingDir／User。未支援 media type／private auth／zstd 皆明確報錯。

驗收：本地 HTTP fixture 測 manifest/index、token、digest mismatch、下載中斷、重試；線上測試以固定 digest 的小 image 作可選 smoke。SHA-256 與 size 不符不得啟用；layer 順序、whiteout／opaque directory 行為有 fixture；絕對路徑／..／symlink／hardlink escape 不得寫出 staging root；限制解壓大小／檔案數，拒絕未允許 device nodes；失敗不發布半成品 image。User 名稱只用 image 內 passwd/group 解析，找不到則報錯。

### M11 — OCI runtime bundle 支援子集（v0.3）

內容：新增 --bundle adapter，不破壞內部 config schema。固定 runtime-spec release/tag，支援 process args/env/cwd/user、root、hostname、必要 namespaces、受限 mounts、cpu/memory/pids。hooks、terminal、任意 devices、LSM 等列為不支援並拒絕。

驗收：自己產生的受限 bundle 執行 BusyBox；create 不執行 workload；created 後改 bundle 不影響 start；不支援欄位明確報錯；挑選適用 OCI tests 並公布 pass/skip/fail 與原因。不能因通過幾個測試宣稱完整 OCI compliant。

### M12 — 個別選修（v0.4）

- Rootless：user namespace、uid/gid maps、setgroups、subuid/subgid、rootless cgroup delegation、storage/network fallback；不是只加 CLONE_NEWUSER。
- exec：先用 nsenter helper 做明確依賴版本；驗證 namespace、credentials、root/cwd、cgroup、security policy 全部一致；之後才研究 pre-Go bootstrap，不能只進 namespace。
- PTY：console、stdin、window resize、Ctrl-C、raw terminal 恢復、detach、終端關閉；先前 pipe attach 不算已支援 -it。
- 三項各自有 ADR、驗收、完成標記，互不作為其他項目的隱含保證。

## 8. 建議模組與 API 邊界

| 模組 | 責任與主要契約 |
| --- | --- |
| cmd/gocontainer | flags、config、輸出、exit status；不直接埋 mount/network 流程 |
| internal/config | Parse/Validate/Normalize；明確 supported fields |
| internal/lifecycle | Create/Start/State/Stop/Delete；持有狀態轉移與 rollback orchestration |
| internal/monitor | process ownership、IPC、wait、logs、pidfd |
| internal/bootstrap | re-exec child init、ready/start 協定、FD allowlist |
| internal/rootfs | Prepare/Mount/Pivot/Unmount；v0.2 OverlayFS/bind |
| internal/cgroup | Create/Apply/AddProcess/ReadStats/KillAll/Remove |
| internal/security | credentials、caps、NNP、seccomp；記錄套用順序 |
| internal/state | flock、atomic write、identity validation、reconciliation |
| internal/network | v0.2 Setup/Teardown/IPAM/port mappings |
| internal/image | v0.3 manifest/blob/config/unpack；不直接啟動程序 |
| internal/oci | v0.3 bundle → 內部 config adapter |
| tests/integration | VM privileged 驗收與 failure injection |
| docs | 架構、ADR、機制實驗、milestone evidence |

先使用具體型別與少量明確介面，不提前設計 plugin engine。每個有外部副作用的資源操作應回傳 resource handle／ownership metadata；cleanup error 必須傳回 lifecycle 聚合。

## 9. 測試與完成定義

一般 CI：gofmt、go vet、go test、config/state/IPAM/manifest 等無特權測試；race detector 用於 state／monitor／IPAM 共享邏輯。race detector 通過不等於 process／mount 沒 race。

Privileged CI：在可丟棄 Linux VM 跑 integration，限制 timeout、CPU、memory 與 process 數；不假設普通 unprivileged container runner 可以完成 namespace/cgroup 測試。

v0.1 最終 E2E：
1. create → state=created，workload marker 未出現。
2. start → logs 出現預期文字，資源上限與 namespace identity 成立。
3. 正常退出、signal 退出、OOM 三種狀態可區分。
4. 另一個 CLI invocation 可 wait／stop／delete。
5. failed setup／exec 和 monitor crash 有可觀察錯誤與可重試清理。
6. 所有測試資源回到基線，使用者 rootfs 保留。
7. README 提供一條從 fresh VM 到 smoke 的流程與實際環境資訊。
8. 文件標明教育用途、已驗證邊界與未支援功能；不把測試成功當成能安全執行任意不可信程式的證明。

## 10. 實作與協作規則

- 一次完成一個 milestone 的最小垂直切面；先看驗收再寫功能。
- 每個 milestone 留三項說明：kernel 提供什麼、自己的程式負責什麼、哪個失敗測試能推翻目前假設。
- AI 可以協助 syscall wrapper、測試和 review；涉及 namespace／credentials／mount 順序時，先提出執行流程和不變條件，再生成實作。
- 遇到額外功能先列進後續版；不因參考專案有 pull／PTY 就加入 v0.1。
- 完成版以驗收矩陣判斷；不以 code size、command 數量或 README feature list 判斷。
- 第一個可開工切片：M0 + M1，產出 Linux VM、doctor、re-exec、barrier、namespace proof 與 setup-error test。

## 11. 來源與閱讀順序

以下均為作者專案、作者文章或官方文件；查閱日期 2026-10-28。連結可能隨 default branch 更新；正式實作時將採用的 commit/tag 固定於 docs/references.md。

### 專案比較

- Liz Rice：https://github.com/lizrice/containers-from-scratch  
  先讀 main.go，看 re-exec 與 namespace 啟動；本次讀到 main.go blob fd86c164aceb00a6a469e98c7da750092f3bb3e1。
- 自己动手写 Docker：https://github.com/xianlubird/mydocker  
  中文長篇主線，章節跨隔離、filesystem、lifecycle、network；本次 README blob aa4accfcbf8adb4e572586f0f1b647da7c153b34。
- Minict：https://github.com/johnyrose/minict  
  讀 README 的明確 non-goals 和外部工具使用；本次 README blob e7a06c31685eb7951578adb83b5efc18900e4bb7。
- MiniContainer：https://github.com/hwang-fu/minicontainer  
  對照後期模組與 feature surface；本次 README blob 7cfa6c689996bf16e17c7702014184607f8eb689。
- Crate：https://github.com/aayushkdev/crate  
  研究 daemonless state、rootless/helper 邊界，注意 resource/security 的未完成項；本次 README blob 21566a4068c871abd7ed0a7780d44017f221797d。
- nixpig：https://nixpig.dev/series/build-a-runtime/  
  lifecycle、IPC、state locking 讀物。系列的 OCI/CRI/containerd 目標大於本規格，亦大於目前文章已展示的範圍。

### 機制與標準

- Linux cgroup v2：https://docs.kernel.org/admin-guide/cgroup-v2.html
- Go process attributes：https://pkg.go.dev/syscall#SysProcAttr
- runc libcontainer：https://github.com/opencontainers/runc/tree/main/libcontainer
- runc namespace bootstrap：https://github.com/opencontainers/runc/blob/main/libcontainer/nsenter/README.md  
  特別閱讀為什麼要在 Go runtime 啟動之前做部分 setns／clone。
- OCI runtime lifecycle：https://github.com/opencontainers/runtime-spec/blob/main/runtime.md
- OCI runtime config：https://github.com/opencontainers/runtime-spec/blob/main/config.md
- OCI image specification：https://github.com/opencontainers/image-spec
- OCI distribution specification：https://github.com/opencontainers/distribution-spec

閱讀節奏：M1 看 Liz Rice → M2–M5 查 kernel／Go 文件與 mydocker → M4/M7 看 nixpig 的 IPC/state → M8–M10 對照 MiniContainer／Minict／Crate → M11 查 OCI 規格與 runc。避免一開始閱讀整個 Docker／runc codebase。

