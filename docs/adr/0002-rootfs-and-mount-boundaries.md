# ADR 0002：Rootfs、mount 與 FD 邊界

日期：2026-11-25（Asia/Taipei）。狀態：已採用，WSL／VM 驗收通過，見 [M2 evidence](../milestones/m2-evidence.md)。

## 執行流程與不變條件

Parent 以 O_DIRECTORY／O_NOFOLLOW／CLOEXEC 開啟 source，拒絕 host root inode，取得非阻塞 exclusive flock，保有 lock 到 child 已回收。Child 透過 FD 5 取得 pinned source 的 inode 身分；parent 不建立 host workspace／lockfile，也不刪除 user rootfs。

Child 由 SysProcAttr 一次建立 PID／UTS／mount／IPC／net namespaces，Go 所有後續 threads 都在這些新 namespaces 中。啟動 thread 維持 M1 的鎖定，private propagation 必須在任何 bind／mount 前生效。

實測直接拿繼承自 parent mount namespace 的 source FD 作 bind 會得到 EINVAL。Child 因此在自己的 namespace 以 O_DIRECTORY／O_NOFOLLOW 重新開啟 source path，並以 dev/inode 核對 pinned FD；path 已被替換時拒絕，核對後使用 child FD，不再重新解析 source。Parent 的 lock 保持有效，child 關閉繼承 FD 不會提前釋放它。

開啟 source 後，child 將自己的 `/tmp` overmount 為 1 MiB、mode 700 的私有 tmpfs，再於其中建立 workspace。這必須晚於 source 的 child-side open，因為 rootfs 可能位於 host `/tmp`。Workspace 的 tmpfs／目錄從未出現在 host，即使 parent 被 SIGKILL，也沒有 host 目錄需要額外恢復清理。

Source 非遞迴 bind 到 workspace，不複製 source 下既有 submount。從 workspace 開啟新 root 的 directory FD，再以 openat＋O_NOFOLLOW 錨定 proc／tmp／dev 目錄。Mount syscall 使用 `/proc/self/fd/<target>`，避免來源 rootfs 內 symlink 將 privileged mount target 導到 host。Device nodes 用 pinned 新 dev tmpfs FD 建立，symlinks 用 os.Root 建立。所有掛載都只出現在 child namespace。

為了讓安全的 FD mount target 在 host proc 仍可用時完成設定，proc／tmp／dev 先掛在新 root 內，再 pivot；proc 仍會因建立於 child 的新 PID namespace 而取得正確 PID 視圖。這是主規格 setup 步驟內的排序細化，並不在 host namespace 掛載。

Rootfs source FD bind 完即關閉；mountpoint／new-root FD 也在 pivot 前關閉。接著 chdir(workspace)，使用 Linux 文件中的 `pivot_root(".", ".")` stack 技巧，detach cwd 所指的 oldroot，最後 chdir("/")。不建立 `.oldroot` 目錄，不修改／刪除 user rootfs 內容來放置 oldroot。

控制與狀態 FD 3／4 原有 CLOEXEC；對額外 FD 使用 close_range(CLOEXEC)，保護意外繼承的 non-CLOEXEC directory FD，又不在多執行緒 Go runtime 中盲目 close 它正在使用的 FD。Payload 只能在 kernel exec 事件後開始執行；此時測試要求 FD 只剩 0／1／2。Parent 額外拒絕 directory stdout／stderr。Go payload 之後自行開的 runtime FD 與繼承 inventory 分開判斷。

## Filesystem 與 network policy

- proc：新 PID namespace 的 procfs，nosuid/nodev/noexec。
- tmp：16 MiB tmpfs，mode 1777，nosuid/nodev。
- dev：1 MiB tmpfs，nosuid/noexec；固定五種字元裝置與 stdio symlinks，沒有 host `/dev` bind。
- network：新的 net namespace，只透過 ioctl 啟用 lo，沒有外部工具、veth 或 host network 設定變更。

Source proc／dev／tmp 必須預先存在且為實體目錄，避免 runtime 為了 setup 在使用者 rootfs 留下額外目錄。固定 BusyBox fixture 已符合此條件。Rootfs 仍可被 payload 寫入，這是 caller 選擇的專用資料；runtime 只鎖住它，不複製、回復或刪除其內容。Flock 是協作鎖，不能防止其他非 runtime 程式直接修改 rootfs；M2 只承諾可信專用素材。

## 失敗與清理

在 READY 前每個取得階段都可由 test-only hooks 注入失敗。Child 失敗即回傳 stage error 並退出；parent 殺掉／wait child 後關閉 source lock。Namespace mount teardown 由 kernel 執行，含私有 workspace；不在 host 盲目 umount 或遞迴刪除使用者路徑。FD 清理錯誤保留診斷並回傳 125，不吞掉後宣稱成功。

M1 的 ready/start、exec event、parent death 與單一 wait owner 保留。歷史 M1 的純機制測試可在 integration binary 內明確允許 host-root 模式；production CLI 與 production child 不提供此模式，缺 rootfs 一律拒絕。

## 參考

- [pivot_root](https://man7.org/linux/man-pages/man2/pivot_root.2.html)：mount restrictions、cwd 與 same-directory oldroot detach 技巧。
- [close_range](https://man7.org/linux/man-pages/man2/close_range.2.html)：CLOEXEC 模式與多執行緒 FD table。
- [netdevice](https://man7.org/linux/man-pages/man7/netdevice.7.html)：ifreq／SIOCGIFFLAGS／SIOCSIFFLAGS。

M2 不實作完整 privileges hardening，也不宣稱可安全執行不可信程式；完整 credentials／capability／seccomp 屬 M6。
