# 模型管理

## Catalog 与缓存

Manifest: id, version, provider, task, format, quantization, files[{relative_path,size,sha256}], archive{url,size,sha256}, capabilities, license, license_url, native_compat, source_commit。不可将未知 checksum 写为虚构值；缺失的 catalog entry 标 unverified，默认拒绝自动下载，G12 审查后填入真实值。对于手工模型 import 也需显式 manifest、校验文件和来源。

默认缓存遵循 os.UserCacheDir（模型可通过 config 覆盖）；布局 `models/<id>/<version>/`；`.partial` staging 同一文件系统；按 id/version 跨进程文件锁；下载到临时文件，限制大小与超时，校验 SHA256，再解包到 staging，检查所有文件后原子 rename。拒绝 `..`、绝对路径、symlink/hardlink、设备文件、zip bomb、超出 manifest 的文件/大小；失败清理临时目录。仅 HTTPS 和受信来源，限制重定向；禁止通过公网 API 传任意下载 URL 或文件路径。

状态：ABSENT → DOWNLOADING → VERIFIED → LOADING → READY → UNLOADING → VERIFIED。错误进入 FAILED（保留错误及可重试属性）；可恢复到 ABSENT/VERIFIED 视文件校验结果。cache 文件 VERIFIED 不代表 model 已加载。并发 load singleflight；加载 lease 期间 refcount>0，unload 返回 conflict/busy 或标 deferred。空闲计时从最后 lease release 起算；只在 refcount=0 卸载。磁盘删除与内存卸载分离，禁止删除活动版本。升级新版本并行存储，切换默认 alias 原子化，不覆盖被使用文件。

## 管理接口

List / Status / Pull / Verify / Import（CLI 本地）/ Load / Unload / Remove。下载任务独立于推理队列；可取消，进度事件无原始音频。Offline 模式禁用 Pull；用户必须显式授权下载。发布版记录模型 license/NOTICE，模型和 runtime 许可分别审核。默认不随 binary 打包大模型。

验收：重复 pull、校验失败、断点/失败清理（续传可后续实现）、并发进程 lock、恶意 archive、磁盘不足、升级回退、active lease unload、idle timer fake clock、worker 重启后 state reset。
