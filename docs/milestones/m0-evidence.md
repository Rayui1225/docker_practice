# M0 驗收紀錄

狀態：完成。2026-10-28 已在 WSL2 與使用者提供的 Linux VM 通過相同來源版本的完整 smoke。此為 M0 完成當時的紀錄；當時 M1 尚未開始。

## 實際環境

| 項目 | WSL2 | VM |
| --- | --- | --- |
| Distribution | Ubuntu 24.04.1 LTS | Ubuntu 24.04.2 LTS |
| Kernel | 6.18.33.2-microsoft-standard-WSL2 | 6.17.0-20-generic |
| 架構 | amd64 | amd64 |
| Go | 1.27.3 | 1.27.3 |
| BusyBox | 1.35.0 static amd64 | 同左 |
| Cgroup | v2 unified，cpu／memory／pids | 同左 |
| Swap | memory.swap.max=0 寫入／讀回通過 | 同左 |
| Build/check 使用者 | WSL 預設 root | rayui，一般使用者 |
| 特權驗收 | root | sudo，報告歸還 rayui ownership |
| 最終 smoke（Asia/Taipei） | 2026-10-28 22:07:53–22:07:54 | 2026-10-28 22:07:12 |
| 工作副本 | /root/gocontainer-m0 | /home/rayui/gocontainer-m0 |

專案專用 parent：`/sys/fs/cgroup/system.slice/gocontainer-lab.service/lab`。兩邊都以 `scripts/provision-cgroup.sh` 建立；VM 一般使用者先完成工具下載、build、check 與 rootfs，再執行特權 smoke。沒有透過 Docker／runc 執行探測。

## 執行命令與結果

```sh
make setup
make build check rootfs
sudo bash scripts/provision-cgroup.sh
make smoke CGROUP_PARENT=/sys/fs/cgroup/system.slice/gocontainer-lab.service/lab
```

兩邊皆通過 gofmt、go vet、Go tests、五項 Python 素材測試與九組 privileged integration cases。整合測試實際輸出：

```text
PASS core doctor
PASS bootstrap scope
PASS non-root rejected
PASS namespace permission failure
PASS controller not enabled (real cgroup)
PASS read-only subtree (private bind mount)
PASS timeout rejected and probes reaped
PASS 10 repeated probes
PASS cleanup and host invariants
```

原始紀錄：

- WSL：[完整 smoke 輸出](evidence/wsl/smoke.log)、[環境與結果 JSON](evidence/wsl/report.json)、[doctor JSON](evidence/wsl/doctor.json)、[mount 基線](evidence/wsl/mountinfo.txt)。
- VM：[完整 smoke 輸出](evidence/vm/smoke.log)、[環境與結果 JSON](evidence/vm/report.json)、[doctor JSON](evidence/vm/doctor.json)、[mount 基線](evidence/vm/mountinfo.txt)。
- Windows：[原生執行測試輸出](evidence/windows/tests.log)、[不支援平台的 doctor 結果](evidence/windows/doctor.json)。Windows test binaries 由固定 WSL Go 交叉編譯，實際在 Windows 執行；runtime doctor 回傳 125，未進行 Linux 探測。
- WSL provisioning：[重跑、移除與重建紀錄](evidence/wsl/provisioning.log)。連續 provisioning 的 MainPID 相同，移除後確認 service cgroup 消失，再重新建立成功。

報告的 `sourceFiles` 保存程式、測試、Makefile、工具版本清單與腳本的 SHA-256；已逐一核對兩環境與 Windows 工作區來源完全相同。M0 驗收當時尚未初始化 Git，因此以這份來源 manifest 作為該次驗收版本識別。

## 對照 M0 spec

| ID | 結果 | 證據／範圍 |
| --- | --- | --- |
| M0-01 | Pass | 使用者提供 VM 的全新專案目錄，依流程下載工具、建置並 smoke；OS 已具備 make／Python／curl 等前置套件，沒有重裝 OS |
| M0-02 | Pass | 精確 Go／BusyBox URL 與 SHA-256 已固定，下載後驗證；目前無外部 Go module |
| M0-03 | Pass | WSL build／check／完整特權 smoke 通過 |
| M0-04 | Pass | 兩邊 core doctor 全部必要檢查通過，含 swap 寫入／讀回 |
| M0-05 | Pass | 以 uid/gid 65534 執行實際 binary，回 125 並回報 euid 不足 |
| M0-06 | Pass | Windows tests 與平台拒絕實機通過；linux/arm64 完成交叉編譯，沒有宣稱在 arm64 實機執行 |
| M0-07 | Pass | 真正 cgroup 子目錄未啟用 subtree controllers 時，core doctor 拒絕 |
| M0-08 | Pass | 私有 mount namespace 內將測試 parent bind/remount 為唯讀，建立 leaf 失敗且 host mounts 不變 |
| M0-09 | Pass | 實際移除 CAP_SYS_ADMIN 後 namespace 探測失敗，child 被回收；host invariants 通過 |
| M0-10 | Pass | Download 與 rootfs 的損壞 checksum 測試拒絕發布；原有效素材保留 |
| M0-11 | Pass | 不同 umask 下重建 manifest 一致；ELF／static／版本／applet／基本執行驗證通過 |
| M0-12 | Pass | 真實阻塞 re-exec helper 的 cancel／deadline 單元測試通過；極短 probe deadline 的實機整合測試有界失敗，無殘留 |
| M0-13 | Pass | 兩邊連續十次 doctor，parent 子目錄回基線，無 `_doctor-probe` 程序殘留 |
| M0-14 | Pass | 單一 make smoke 完成檢查並保存完整輸出，無必要項 skip |

## 完成範圍

這份證據驗證的是 M0 開發環境與探測工具。Namespace probe、cgroup leaf 的限額讀回及 BusyBox 直接執行，不等同已提供容器 `run`、rootfs 隔離、完整 PID 1、OOM／CPU throttling 驗收或安全策略。

SIGKILL／host crash 後空 cgroup 的自動恢復尚未提供；詳見 [ADR 0000](../adr/0000-environment-probes.md)。原始碼與報告已保存於本地工作區，VM 的工作副本與專用 service 保留供後續開發。
