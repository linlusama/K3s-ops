#!/usr/bin/env python
"""Per-build Node tools for Jenkins, compatible with Python 2.7 and Python 3."""
from __future__ import print_function

import fcntl
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile


def normalize_version(value):
    version = re.sub(r'^(?:node\s*|v)', '', value.strip().lower())
    if not re.match(r'^[1-9][0-9]*(?:\.(?:0|[1-9][0-9]*)){0,2}$', version):
        raise ValueError('Node version must be node18, 18, 18.20 or 18.20.8')
    if len(version)>32 or not 10 <= int(version.split('.')[0]) <= 2147483647:
        raise ValueError('Node version must be at least 10')
    return version


def shell_quote(value):
    return "'" + value.replace("'", "'\"'\"'") + "'"


def executable(name):
    for directory in os.environ.get('PATH', '').split(os.pathsep):
        candidate = os.path.join(directory, name)
        if os.path.isfile(candidate) and os.access(candidate, os.X_OK):
            return os.path.realpath(candidate)
    raise RuntimeError('Required executable not found: ' + name)


def primary_image(version):
    major = int(version.split('.')[0])
    suffix = '-bookworm-slim' if major >= 20 else '-bullseye-slim' if major >= 14 else ''
    return 'node:' + version + suffix


def ensure_image(settings, image):
    docker = settings['docker']
    with open(os.devnull, 'wb') as quiet:
        if subprocess.call([docker, 'image', 'inspect', image], stdout=quiet, stderr=quiet) == 0:
            return
        locks = os.path.join(settings['cache'], 'locks')
        if not os.path.isdir(locks):
            try:
                os.makedirs(locks)
            except OSError:
                if not os.path.isdir(locks):
                    raise
        lock_name = hashlib.sha256(image.encode('utf-8')).hexdigest() + '.lock'
        with open(os.path.join(locks, lock_name), 'a') as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            if subprocess.call([docker, 'image', 'inspect', image], stdout=quiet, stderr=quiet) == 0:
                return
            print('Downloading Node build image ' + image, file=sys.stderr)
            mirror = 'docker.m.daocloud.io/library/' + image
            if subprocess.call(['timeout', '300', docker, 'pull', mirror]) == 0:
                subprocess.check_call([docker, 'tag', mirror, image])
            else:
                subprocess.check_call(['timeout', '300', docker, 'pull', image])


def prepare(version, directory, workspace):
    version = normalize_version(version)
    directory = os.path.abspath(directory)
    workspace = os.path.realpath(workspace)
    if not os.path.isdir(workspace):
        raise ValueError('Jenkins workspace does not exist')
    bindir = os.path.join(directory, 'bin')
    if not os.path.isdir(bindir):
        os.makedirs(bindir)
    cache = os.path.join(os.path.expanduser('~'), '.cache', 'k3sops-node')
    try:
        system_node = executable('node')
    except RuntimeError:
        system_node = None
    settings = {'version': version, 'image': primary_image(version), 'docker': executable('docker'),
                'systemNode': system_node, 'workspace': workspace, 'cache': cache}
    ensure_image(settings, settings['image'])
    actual = subprocess.check_output([settings['docker'], 'run', '--rm', '--network', 'none', settings['image'], 'node', '-p', 'process.versions.node']).decode().strip()
    if actual != version and not actual.startswith(version + '.'):
        raise RuntimeError('Downloaded Node version does not match the requested version')
    settings['actualVersion'] = actual
    script = os.path.join(directory, 'runtime.py')
    if os.path.realpath(__file__) != os.path.realpath(script):
        shutil.copyfile(__file__, script)
    with open(os.path.join(directory, 'selection.json'), 'w') as stream:
        json.dump(settings, stream)
    for tool in ['node', 'npm', 'npx', 'yarn', 'pnpm', 'corepack', 'docker']:
        path = os.path.join(bindir, tool)
        with open(path, 'w') as stream:
            stream.write('#!/bin/sh\nexec ' + shell_quote(sys.executable) + ' ' + shell_quote(script) + ' tool ' + shell_quote(tool) + ' "$@"\n')
        os.chmod(path, 0o755)
    print('Node.js ' + actual + ' ready (requested ' + version + ')')


def selected_image(settings, original):
    known = [value for value in os.environ.get('K3SOPS_ORIGINAL_NODE_IMAGES', '').split('\n') if value]
    is_node = re.match(r'^(?:(?:docker\.io|docker\.m\.daocloud\.io)/library/)?node[:@]', original)
    is_internal = re.match(r'^[^/]+/[^/]+/node-base[:@]', original)
    if not is_node and not is_internal and original not in known:
        return None
    if '-alpine' in original:
        return 'node:' + settings['version'] + '-alpine'
    return settings['image']


def docker_command(settings, args):
    command = list(args)
    temporary = None
    if (command and command[0] in ['run', 'pull', 'inspect', 'create']) or command[:2] == ['image', 'inspect']:
        for index, value in enumerate(command[1:], 1):
            image = selected_image(settings, value)
            if image:
                ensure_image(settings, image)
                command[index] = image
    if command[:1] == ['build'] or command[:2] == ['buildx', 'build']:
        context = command[-1] if command else ''
        if not context or context == '-' or not os.path.isdir(context):
            raise ValueError('Selected Node builds require a local Docker build context')
        original = os.path.join(context, 'Dockerfile')
        file_index = None
        for index, value in enumerate(command[:-1]):
            if value in ['-f', '--file']:
                file_index = index + 1
                original = command[file_index]
            elif value.startswith('--file='):
                file_index = index
                original = value.split('=', 1)[1]
        if not os.path.isfile(original):
            raise ValueError('Dockerfile not found for selected Node build')
        with open(original, 'rb') as stream:
            source = stream.read().decode('utf-8')

        def replace_from(match):
            image = selected_image(settings, match.group(2))
            if not image:
                return match.group(0)
            ensure_image(settings, image)
            return match.group(1) + image

        updated = re.sub(r'(?im)^(\s*FROM\s+(?:--platform=\S+\s+)?)(\S+)', replace_from, source)
        if updated != source:
            fd, temporary = tempfile.mkstemp(prefix='.k3sops-node-', suffix='.Dockerfile', dir=os.path.dirname(os.path.abspath(original)))
            with os.fdopen(fd, 'wb') as stream:
                stream.write(updated.encode('utf-8'))
            if file_index is None:
                insert_at = 1 if command[:1] == ['build'] else 2
                command[insert_at:insert_at] = ['-f', temporary]
            else:
                command[file_index] = '--file=' + temporary if command[file_index].startswith('--file=') else temporary
    try:
        return subprocess.call([settings['docker']] + command)
    finally:
        if temporary:
            os.unlink(temporary)


def node_command(settings, tool, args):
    # These trusted pipeline utilities orchestrate Docker on the Jenkins host.
    # Project build commands and project-owned scripts use the selected image.
    if tool == 'node' and args and re.search(r'(^|/)(common/(?:test-b-frontends/|test-b-expansion/|frontend-build-command\.js))', args[0]):
        if not settings['systemNode']:
            raise RuntimeError('The shared pipeline requires a host Node installation')
        return subprocess.call([settings['systemNode']] + args)
    current = os.path.realpath(os.getcwd())
    workspace = settings['workspace']
    if current != workspace and not current.startswith(workspace + '/') and not current.startswith(workspace + '@tmp/'):
        raise ValueError('Node build directory is outside the Jenkins workspace')
    project = hashlib.sha256(workspace.encode('utf-8')).hexdigest()[:16]
    cache = os.path.join(settings['cache'], settings['version'], project)
    if not os.path.isdir(cache):
        try:
            os.makedirs(cache)
        except OSError:
            if not os.path.isdir(cache):
                raise
    for name in ['npm', 'yarn']:
        directory = os.path.join(cache, name)
        if not os.path.isdir(directory):
            try:
                os.makedirs(directory)
            except OSError:
                if not os.path.isdir(directory):
                    raise
    # Jenkins also invokes Node with here-documents and pipes. Docker must attach
    # stdin so those configuration adapters execute instead of silently exiting.
    command = [settings['docker'], 'run', '--rm', '-i', '--init', '--network', 'host', '--cpus=2', '--memory=3500m', '--pids-limit=512',
               '--user', str(os.getuid()) + ':' + str(os.getgid()), '-e', 'HOME=/node-cache/home', '-e', 'npm_config_cache=/node-cache/npm',
               '-e', 'npm_config_prefix=/node-cache/global', '-e', 'YARN_CACHE_FOLDER=/node-cache/yarn', '-e', 'COREPACK_HOME=/node-cache/corepack',
               '-v', workspace + ':' + workspace, '-v', cache + ':/node-cache', '-w', current]
    # Older jobs configure these absolute cache paths. Keep them writable and
    # isolated by Node version without mounting the Jenkins user's home.
    command += ['-v', os.path.join(cache, 'npm') + ':/var/lib/jenkins/.npm-cache',
                '-v', os.path.join(cache, 'yarn') + ':/var/lib/jenkins/.yarn-cache']
    temporary = workspace + '@tmp'
    if os.path.isdir(temporary):
        command += ['-v', temporary + ':' + temporary]
    for name in sorted(os.environ):
        if re.match(r'^(?:VUE_APP_|VITE_|NUXT_|NEXT_PUBLIC_|REACT_APP_|GATSBY_|ASTRO_|PUBLIC_|FRONTEND_|SECONDARY_FRONTEND_|npm_config_|NPM_CONFIG_|NPM_TOKEN$|NODE_AUTH_TOKEN$|YARN_|SASS_BINARY_SITE$|BUILD_|APP$|CI$|NODE_ENV$|NODE_OPTIONS$|TZ$|GIT_BRANCH$|HTTP_PROXY$|HTTPS_PROXY$|NO_PROXY$)', name):
            if name.lower() not in ['npm_config_cache', 'npm_config_prefix'] and name not in ['YARN_CACHE_FOLDER', 'COREPACK_HOME']:
                command += ['-e', name]
    runner = 'mkdir -p "$HOME"; export PATH=/node-cache/global/bin:$PATH; if [ "$1" = pnpm ] && ! command -v pnpm >/dev/null 2>&1; then shift; exec corepack pnpm "$@"; fi; exec "$@"'
    command += [settings['image'], 'sh', '-eu', '-c', runner, 'k3sops-node', tool] + args
    return subprocess.call(command)


def main():
    if sys.argv[1:2] == ['prepare'] and len(sys.argv) == 5:
        prepare(*sys.argv[2:])
        return 0
    if sys.argv[1:2] != ['tool'] or len(sys.argv) < 3:
        raise ValueError('Usage: runtime.py prepare VERSION TOOL_DIR WORKSPACE')
    with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), 'selection.json')) as stream:
        settings = json.load(stream)
    if sys.argv[2] == 'docker':
        return docker_command(settings, sys.argv[3:])
    return node_command(settings, sys.argv[2], sys.argv[3:])


if __name__ == '__main__':
    try:
        sys.exit(main())
    except (ValueError, RuntimeError, OSError, subprocess.CalledProcessError) as error:
        print('Node build setup failed: ' + str(error), file=sys.stderr)
        sys.exit(1)
