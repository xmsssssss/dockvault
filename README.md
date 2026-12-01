# DockVault — Docker 容器持久化与数据库智能备份平台

DockVault 是一款专为 Linux Docker 环境设计的轻量级前后端一体化备份与跨机灾备恢复系统（Go + Vue 3 + SQLite 单容器部署）。

## 核心特性

- **多容器协同与数据库热备**
  - 支持 **热备模式**（不停机 + `docker exec` 逻辑导出 MySQL/MariaDB、PostgreSQL、Redis/Valkey、MongoDB、SQLite）
  - 支持 **协同冷备**（按 `StopOrder` 依次停止关联容器 -> 一致性打包 -> 逆序拉起）与 **暂停冻结 (`pause`/`unpause`)**
  - 支持从宿主机 Docker 自动发现容器、Compose 栈与命名卷，并保留 `.gitignore` 风格排除规则
- **OpenList 存储双协议接入与多服务器隔离**
  - 原生支持 **OpenList REST API**（自动续期 Token + 流式 PUT）与 **WebDAV**（`/dav/`）及本地存储
  - 按 `/{base_path}/{server_id}/{project}/{YYYY-MM}/` 隔离多台服务器来源，互不冲突、互不误删
- **压缩、加密与保留轮替**
  - 支持 `tar.zst` (Zstandard) 与 `tar.gz`，可选流式 AES-256-GCM 归档加密与 SHA-256 校验
  - 支持单项目 **按数量轮替保留**（如最多保留 10 份，仅当新备份成功后才清理最旧备份）+ 可选本地热缓存
  - 支持无变化跳过、上传限速、失败指数退避重试、磁盘空间保护、Pre/Post Hook
- **新服务器跨机恢复中心**
  - 自动读取备份附带的 `.manifest.json`（含容器运行参数快照、参考 `docker-compose.yml` 与归档文件树）
  - 支持 **在新服务器部署新容器 -> 选择容器 -> 选定备份 -> 直接还原挂载卷或热导入数据库**（自动停启容器并保留数字 UID/GID）
  - 支持在线浏览器搜索归档文件列表并单独提取下载任意单文件
- **安全与自身灾备**
  - 账号密码登录、登录防爆破限流、TOTP 两步验证 (2FA)、操作审计日志
  - 支持 **系统自身配置/数据库定时热备 (`VACUUM INTO`)** 至 OpenList，并支持一键导出/导入与从远程恢复自身

## Linux Docker 快速部署

```bash
docker compose up -d --build
```

访问 `http://<服务器IP>:8090` 完成管理员账号与节点标识初始化。

## 本地开发运行

```bash
# 1. 构建前端（产物自动嵌入 internal/api/web/dist）
cd frontend && npm install && npm run build && cd ..

# 2. 启动后端服务
go run .
```
