import importlib.util,json,os,subprocess,tempfile,unittest
from pathlib import Path
from unittest.mock import patch
spec=importlib.util.spec_from_file_location('runtime',Path(__file__).with_name('frontend_node_runtime.py'))
runtime=importlib.util.module_from_spec(spec);spec.loader.exec_module(runtime)
class NodeRuntimeTest(unittest.TestCase):
 def setUp(self):
  self.directory=tempfile.TemporaryDirectory();self.addCleanup(self.directory.cleanup);self.root=Path(self.directory.name).resolve()
  self.settings={'docker':'/usr/bin/docker','version':'18','image':'node:18-bullseye-slim','cache':str(self.root/'cache'),'workspace':str(self.root),'systemNode':'/host/node'}
 def test_version_input_and_image_family(self):
  for value in ['18','node18','v18.20.8','Node 18.20']:self.assertTrue(runtime.normalize_version(value).startswith('18'))
  for value in ['', '18;id', '$(id)', '18-alpine','09','18.01']:
   with self.assertRaises(ValueError):runtime.normalize_version(value)
  self.assertEqual(runtime.primary_image('22.1.0'),'node:22.1.0-bookworm-slim');self.assertEqual(runtime.selected_image(self.settings,'node:14-alpine'),'node:18-alpine');self.assertIsNone(runtime.selected_image(self.settings,'nginx:alpine'))
 def test_existing_image_does_not_download(self):
  with patch.object(runtime.subprocess,'call',return_value=0) as call:runtime.ensure_image(self.settings,self.settings['image'])
  self.assertEqual(call.call_count,1);self.assertEqual(call.call_args.args[0][1:3],['image','inspect'])
 def test_missing_image_downloaded_and_cached(self):
  with patch.object(runtime.subprocess,'call',side_effect=[1,1,0]) as call,patch.object(runtime.subprocess,'check_call') as check:runtime.ensure_image(self.settings,self.settings['image'])
  self.assertEqual(call.call_count,3);self.assertIn('docker.m.daocloud.io/library/node:18-bullseye-slim',call.call_args.args[0]);self.assertEqual(check.call_args.args[0],['/usr/bin/docker','tag','docker.m.daocloud.io/library/node:18-bullseye-slim','node:18-bullseye-slim'])
 def test_missing_registry_version_fails_without_substitution(self):
  with patch.object(runtime.subprocess,'call',side_effect=[1,1,1]),patch.object(runtime.subprocess,'check_call',side_effect=subprocess.CalledProcessError(1,['docker','pull'])) as check:
   with self.assertRaises(subprocess.CalledProcessError):runtime.ensure_image(self.settings,'node:99-bookworm-slim')
  self.assertIn('node:99-bookworm-slim',check.call_args.args[0])
 def test_npm_uses_selected_image_and_persistent_project_cache(self):
  with patch.object(runtime.os,'getcwd',return_value=str(self.root)),patch.object(runtime.subprocess,'call',return_value=0) as call:runtime.node_command(self.settings,'npm',['run','build:dev'])
  args=call.call_args.args[0];self.assertIn('node:18-bullseye-slim',args);self.assertIn('HOME=/node-cache/home',args);self.assertTrue(any(x.endswith(':/var/lib/jenkins/.yarn-cache') for x in args));self.assertEqual(args[-3:],['npm','run','build:dev']);self.assertIn(str(self.root)+':'+str(self.root),args)
 def test_piped_source_reaches_the_selected_node_container(self):
  docker=self.root/'stdin-docker'
  docker.write_text('#!/usr/bin/env python3\nimport sys\nif "-i" in sys.argv[1:] or "--interactive" in sys.argv[1:]:sys.stdout.buffer.write(sys.stdin.buffer.read())\n')
  docker.chmod(0o755);self.settings['docker']=str(docker)
  source='console.log("configuration adapter executed");\n'
  code='import json,os,sys;sys.path.insert(0,sys.argv[1]);import frontend_node_runtime as runtime;settings=json.loads(sys.argv[2]);os.chdir(settings["workspace"]);sys.exit(runtime.node_command(settings,"node",[]))'
  result=subprocess.run([__import__('sys').executable,'-c',code,str(Path(__file__).parent.resolve()),json.dumps(self.settings)],input=source.encode(),stdout=subprocess.PIPE,stderr=subprocess.PIPE,timeout=10)
  self.assertEqual(result.returncode,0,result.stderr.decode())
  self.assertEqual(result.stdout.decode(),source,'The Node wrapper discarded a here-document instead of forwarding it to Docker')
 def test_shared_build_orchestrator_keeps_host_docker_access(self):
  with patch.object(runtime.subprocess,'call',return_value=0) as call:runtime.node_command(self.settings,'node',['pipeline/common/test-b-expansion/build.js','app'])
  self.assertEqual(call.call_args.args[0][0],'/host/node')
 def test_docker_run_and_multistage_dockerfile_use_selected_node(self):
  file=self.root/'Dockerfile';file.write_text('FROM node:14-alpine AS build\nRUN npm run build\nFROM nginx:alpine\n')
  def call(args):
   if 'build' in args and '-f' in args:
    temporary=Path(args[args.index('-f')+1]);self.assertIn('FROM node:18-alpine AS build',temporary.read_text());self.assertIn('FROM nginx:alpine',temporary.read_text())
   return 0
  with patch.object(runtime,'ensure_image'),patch.object(runtime.subprocess,'call',side_effect=call) as run:
   runtime.docker_command(self.settings,['run','--rm','node:14','npm','run','build']);self.assertIn(self.settings['image'],run.call_args.args[0]);runtime.docker_command(self.settings,['build','-t','app:1',str(self.root)])
  self.assertEqual(file.read_text(),'FROM node:14-alpine AS build\nRUN npm run build\nFROM nginx:alpine\n');self.assertFalse(list(self.root.glob('.k3sops-node-*')))
 def test_concurrent_downloads_pull_once(self):
  docker=self.root/'docker';docker.write_text('#!/usr/bin/env python3\nimport sys,time\nfrom pathlib import Path\np=Path(__file__).parent\nif sys.argv[1:3]==["image","inspect"]:sys.exit(0 if (p/"downloaded").exists() else 1)\nif sys.argv[1]=="pull":\n with (p/"pulls").open("a") as f:f.write("pull\\n")\n time.sleep(0.15)\n (p/"downloaded").touch()\n');docker.chmod(0o755);self.settings['docker']=str(docker)
  script='import sys,json;sys.path.insert(0,sys.argv[1]);import frontend_node_runtime as r;r.ensure_image(json.loads(sys.argv[2]),"node:18-bullseye-slim")'
  timeout=self.root/'timeout';timeout.write_text('#!/bin/sh\nshift\nexec \"$@\"\n');timeout.chmod(0o755)
  environ=dict(os.environ,PATH=str(self.root)+':'+os.environ['PATH'])
  processes=[subprocess.Popen(['python3','-c',script,str(Path(__file__).parent),json.dumps(self.settings)],stdout=subprocess.PIPE,stderr=subprocess.PIPE,env=environ) for _ in range(2)]
  for process in processes:
   out,err=process.communicate(timeout=10);self.assertEqual(process.returncode,0,err)
  self.assertEqual((self.root/'pulls').read_text(),'pull\n')
if __name__=='__main__':unittest.main()
