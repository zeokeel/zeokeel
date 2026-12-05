status: skip

# @deepseek-ai/dsh-experimental-webworker-packer → 不做（HANDOFF §7 D4）

构建期打包器（`bin.js`，不是宿主插件）：把一个已发布 profile 的 bundle 集合打成浏览器 worker 挂载的 gzip base tar VFS 镜像，按惰性页面分片出 overlay 归档，并把不透明数据树打成有序 overlay tar。

为什么不移植：D4；它只为 `webworker-runtime` 的浏览器预览部署服务，属构建脚本；ZeoKeel 的宿主是 Go 进程，不存在"浏览器里挂 VFS 跑宿主树"的形态。

影响：没有浏览器预览的打包产物链，也就没有对应的 profile 分发方式。
