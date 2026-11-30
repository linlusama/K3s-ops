#!/usr/bin/env python3
"""Build standalone stdio clients; bundles contain only a public CA, never tokens."""
import argparse,hashlib,json,os,shutil,subprocess,tarfile,tempfile,zipfile
from pathlib import Path

p=argparse.ArgumentParser();p.add_argument('--out',required=True);p.add_argument('--ca');p.add_argument('--server',default=os.getenv('K3SOPS_MCP_PUBLIC_URL'));p.add_argument('--version',default='1.2.0');a=p.parse_args()
if not a.server:
 p.error('specify --server or K3SOPS_MCP_PUBLIC_URL for your deployment')
root=Path(__file__).resolve().parents[1];out=Path(a.out).resolve();out.mkdir(parents=True,exist_ok=True)
ca=Path(a.ca).read_bytes() if a.ca else None
if ca and (b'PRIVATE KEY' in ca or b'BEGIN CERTIFICATE' not in ca):raise SystemExit('Only a public CA certificate may be bundled')
readme='''# Ops MCP VERSION_PLACEHOLDER

1. 将 ops-mcp（Windows 为 ops-mcp.exe）放到固定目录，并加入 PATH，或始终使用完整路径。
2. 在 Ops 平台入口登录本人账号，点击顶部 MCP，创建「跟随网页权限」个人 Token。
3. 执行 ops-mcp login --server SERVER_PLACEHOLDER
   按隐藏输入提示粘贴 Token；不要把 Token 写入命令参数、项目代码或 AI 对话。
4. 执行 ops-mcp doctor 验证身份；执行 ops-mcp config，将输出添加到 AI 工具的 stdio MCP 配置。
5. 每台电脑使用独立 Token；ops-mcp logout 会尝试撤销服务端 Token 并删除本机凭据。

客户端不包含集群或 Jenkins 凭据。Mac/Linux 使用 0600 文件；Windows 凭据位于本人的配置目录，
请保留该目录的默认个人访问权限。构建时不需要 Node/Python/Java 运行环境。
源码发布需要分支和完整提交 SHA，可在 login 追加 --project-dir 指向本地仓库，以读取分支提交。
镜像发布使用 sha256 摘要。发布前调用 release_options 确认应用已适配。
查询变量用 environment_get；新增修改先 environment_plan 再 environment_apply，生效会滚动重启。
使用 ops_page_actions 查询授权的网页操作，再用 ops_page_call 读取或按网页流程操作。
「跟随网页权限」按当前角色校验页面、动作及业务和命名空间。
日志查询用 logs_search，联合排查用 logs_diagnose；用 task_get 跟踪变更，等待卡住时可 environment_stop_waiting。
HTTPS 连接会验证证书，可通过 --ca-file 指定公共 CA。HTTP 接入需要在平台显式启用。
'''
readme=readme.replace('VERSION_PLACEHOLDER',a.version)
readme=readme.replace('SERVER_PLACEHOLDER',a.server+(' --ca-file /绝对路径/ops-ca.pem' if ca and a.server.startswith('https://') else ''))
files=[]
for system,arch in [('darwin','arm64'),('darwin','amd64'),('linux','amd64'),('linux','arm64'),('windows','amd64')]:
 with tempfile.TemporaryDirectory(prefix='ops-mcp-') as tmp:
  stage=Path(tmp);exe='ops-mcp.exe' if system=='windows' else 'ops-mcp'
  env={**os.environ,'GOOS':system,'GOARCH':arch,'CGO_ENABLED':'0'}
  subprocess.run(['go','build','-trimpath','-ldflags',f'-s -w -X main.version={a.version}','-o',str(stage/exe),'./cmd/ops-mcp'],cwd=root/'backend',env=env,check=True,timeout=300)
  if ca:(stage/'ops-ca.pem').write_bytes(ca)
  (stage/'README.md').write_text(readme)
  filename=f'ops-mcp-{system}-{arch}'+('.zip' if system=='windows' else '.tar.gz');target=out/filename
  if system=='windows':
   with zipfile.ZipFile(target,'w',compression=zipfile.ZIP_DEFLATED) as z:
    for f in sorted(stage.iterdir()):z.write(f,arcname=f.name)
  else:
   with tarfile.open(target,'w:gz') as z:
    for f in sorted(stage.iterdir()):z.add(f,arcname=f.name)
  files.append(target);print(json.dumps({'file':filename,'bytes':target.stat().st_size}),flush=True)
(out/'SHA256SUMS').write_text(''.join(hashlib.sha256(f.read_bytes()).hexdigest()+'  '+f.name+'\n' for f in files))
