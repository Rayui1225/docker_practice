# Milestone Two — Rootfs 與掛載邊界

日期：2026-11-25（Asia/Taipei）。狀態：已實作並通過 WSL／VM 驗收，見 [M2 evidence](docs/milestones/m2-evidence.md)。

依據主規格 M2。沿用 M1 的 re-exec、READY／START、exec event 與單一 wait owner；加入真正的 rootfs 切換、容器 proc／dev／tmp，以及獨立 network namespace。

## CLI 與前置條件

```sh
make rootfs
sudo ./bin/gocontainer run --rootfs ./testdata/rootfs --hostname demo -- /bin/sh -c 'hostname; ps; echo hello'
make integration-m2
make smoke CGROUP_PARENT=/sys/fs/cgroup/system.slice/gocontainer-lab.service/lab
```

- 公開 run 必須指定 `--rootfs`；CLI 將相對路徑轉絕對路徑，payload 指令仍必須是容器內絕對路徑。
- 拒絕 host `/`、rootfs symlink、非目錄，以及不是實體目錄的 proc／dev／tmp 掛載點。
- Rootfs 是可信、專用的本地目錄；同一 inode 的可寫 rootfs 同時只能有一個 run，使用非阻塞 flock 拒絕衝突。
- 預設新的 PID／UTS／mount／IPC／network namespaces，只啟用 loopback，不建立 veth、route、DNS、NAT 或 port mapping。
- Stdin=/dev/null，stdout/stderr 直接轉接；拒絕 directory stdio，避免將 host directory FD 傳進 payload。
- 沿用 M1 的退出碼、setup timeout、argv／env 與 ptrace exec 成功證據契約；加入 rootfs setup 的失敗階段與清理錯誤。

## 啟動順序與 ownership

1. Parent 開啟並鎖住 rootfs directory FD，驗證掛載點；不建立 host 暫存目錄或 lockfile。
2. Child 在五個新 namespaces 啟動，以 FD 5 接收 rootfs source；控制／狀態仍是 FD 3／4。
3. 設 recursive private propagation、hostname，啟用 lo。
4. Child 在自己的 mount namespace 重新開啟 source path，核對 dev/inode 與繼承的 pinned FD 相同，再建立只存在 child 的 tmpfs workspace，非遞迴 bind 新開啟的 source FD；以安全 directory FD 錨定掛載點，在新 root 內建立 proc、tmpfs tmp 與 tmpfs dev。
5. 使用 `pivot_root(".", ".")` 及 detach oldroot，不在使用者 rootfs 建立 oldroot 目錄；最後 cwd=/。
6. Rootfs directory FD 關閉；其他額外 FD 標 CLOEXEC。設定成功才傳 READY。
7. 沿用 M1 的 START／EXECING／kernel exec event；exec 停點只允許 FD 0／1／2。
8. 終止／失敗後回收 child，workspace 與 namespace mounts 隨之消失；parent 關閉 rootfs lock，不刪 user rootfs。Parent 被 SIGKILL 時亦無 host workspace 留存。

Proc 掛載在新 PID namespace 中，帶 nosuid/nodev/noexec。Tmp 是 mode 1777、16 MiB 的 tmpfs，帶 nosuid/nodev。Dev 是 1 MiB tmpfs，包含 null／zero／full／random／urandom 及 fd／stdin／stdout／stderr symlinks；不提供 PTY。

## 驗收矩陣

| ID | 案例 | 必須觀察到的結果 |
| --- | --- | --- |
| M2-01 | CLI 與輸入 | 缺 rootfs、host root、非法型別／symlink 明確拒絕，沒有 payload |
| M2-02 | Rootfs 與 PID 視圖 | BusyBox／static helper 從 rootfs 執行，PID=1，ps／proc 只見 namespace 內程序 |
| M2-03 | Host 路徑邊界 | Host-only marker、host PID proc 路徑、oldroot／cwd traversal 均無法取得 host marker |
| M2-04 | FD 邊界 | 故意留下非 CLOEXEC host directory FD，payload exec 停點仍只有 0／1／2；directory stdio 被拒 |
| M2-05 | Proc／tmp／dev | mount 類型與 flags、tmp mode、裝置 major/minor 及基本讀寫結果正確 |
| M2-06 | Network none | net namespace identity 不同，只見 lo 且為 UP；loopback 通訊成功，host listener 與外部網路不可達 |
| M2-07 | Host 不變 | Host hostname／namespace／mount table 不變，host marker 與 rootfs source 保留 |
| M2-08 | 掛載失敗注入 | workspace／bind／proc／tmp／dev／pivot／oldroot detach 各階段失敗均不執行 payload、無 host mount／暫存目錄殘留 |
| M2-09 | Writable rootfs 鎖 | 同 rootfs 並行 run 被拒，前一 run 結束後可再使用 |
| M2-10 | 退出與 timeout | 正常 exit／126／127、setup timeout、parent death 仍符合 M1 契約，user rootfs 不被刪除 |
| M2-11 | 重複執行 | 20 次成功／失敗循環後 child、mount、暫存 workspace 回基線 |
| M2-12 | 回歸與跨環境 | M0、M1 機制回歸及 M2 在 WSL／VM 全通過；一般測試不需 root |

故障注入只存在 integration test binary；公開 CLI 不增加測試 flags。測試有外層 watchdog，evidence 保存真實輸出、環境與 source SHA-256。正式完成以 VM 驗收為準。

## 階段界線

仍是可信 workload 的 rootful 教學 runtime。PID 1 supervisor、完整 signals／reaper、cgroup workload 限制、capability／NNP／seccomp、OverlayFS／bind volumes 與對外網路皆留待後續 milestone。M2 路徑／FD 驗收不是完整安全 sandbox 的宣告。
