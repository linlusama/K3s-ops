# K3s Ops environment persistence v1. Python 2.7/3 compatible; JSON only.
from __future__ import print_function
import copy
import json
import os
import re
import sys


def order_environment_dependencies(rows):
    by_name = {row['name']: row for row in rows}
    if len(by_name) != len(rows):
        return rows
    result, visiting, done = [], set(), set()

    def visit(name):
        if name in done:
            return
        if name in visiting:
            raise ValueError('environment dependency cycle')
        visiting.add(name)
        row = by_name[name]
        text = (row.get('value') or '').replace('$$', '')
        for dependency in re.findall(r'\$\(([A-Za-z_][A-Za-z0-9_]*)\)', text):
            if dependency != name and dependency in by_name:
                visit(dependency)
        visiting.remove(name)
        done.add(name)
        result.append(row)

    try:
        for row in rows:
            visit(row['name'])
    except ValueError:
        return rows
    return result


def clear_alternate_environment_sources(document):
    # apply merges EnvVar maps by name. Omitting the old source does not clear it
    # when the field was added outside last-applied (for example by the UI).
    # JSON null explicitly removes the other source in the strategic merge.
    pod = document.get('spec', {}).get('template', {}).get('spec', {})
    for field in ['containers', 'initContainers']:
        for container in pod.get(field, []):
            seen = set()
            for row in container.get('env', []):
                name = row['name']
                if name in seen:
                    raise ValueError('duplicate environment variable name: ' + name)
                seen.add(name)
                if row.get('valueFrom') is not None:
                    if row.get('value') not in [None, '']:
                        raise ValueError('conflicting environment sources: ' + row.get('name', ''))
                    row['value'] = None
                    # valueFrom is itself a merged map. Switching a ConfigMap
                    # binding to a Secret (or a downward field) must also remove
                    # the previous reference, even when apply never owned it.
                    sources = ['configMapKeyRef', 'secretKeyRef', 'fieldRef', 'resourceFieldRef']
                    selected = [key for key in sources if row['valueFrom'].get(key) is not None]
                    if len(selected) != 1:
                        raise ValueError('conflicting environment references: ' + row.get('name', ''))
                    for key in sources:
                        if key != selected[0]:
                            row['valueFrom'][key] = None
                else:
                    row['valueFrom'] = None
    validate_required_database_environment(document)
    return document


def validate_required_database_environment(document):
    raw = document.get('metadata', {}).get('annotations', {}).get('k3s-ops.io/nacos')
    if not raw:
        return
    required = json.loads(raw).get('target', {}).get('requiredEnv') or []
    if not required:
        return
    if len(required) > 100 or any(not isinstance(name, (str, type(u''))) or not re.match(r'^(DB|MYSQL|SPRING_DATASOURCE)_[A-Z0-9_]+$', name) for name in required):
        raise ValueError('invalid required database environment metadata')
    containers = document.get('spec', {}).get('template', {}).get('spec', {}).get('containers', [])
    variables = {row['name']: row for row in containers[0].get('env', [])} if containers else {}

    def configured(name, visiting):
        if name in visiting:
            return False
        row = variables.get(name) or {}
        source = row.get('valueFrom') or {}
        if source:
            ref = source.get('configMapKeyRef') or {}
            return ref.get('name') != 'middleware-optional-env'
        value = row.get('value') or ''
        if not value or '${' in value:
            return False
        references = re.findall(r'\$\(([A-Za-z_][A-Za-z0-9_]*)\)', value.replace('$$', ''))
        return all(configured(dependency, visiting | {name}) for dependency in references)

    missing = sorted(name for name in required if not configured(name, set()))
    if missing:
        raise ValueError('required database environment is not configured: ' + ', '.join(missing))


def merge_environment(desired, current):
    result = copy.deepcopy(desired)
    if not current:
        # A checked-in template must never recreate overrides from an old UID.
        result.setdefault('metadata', {}).setdefault('annotations', {}).pop('k3s-ops.io/environment-overrides', None)
        return clear_alternate_environment_sources(result)
    meta = current.get('metadata', {})
    target = result.get('metadata', {})
    if (current.get('kind', '').lower(), meta.get('namespace'), meta.get('name')) != (result.get('kind', '').lower(), target.get('namespace'), target.get('name')):
        raise ValueError('environment target mismatch')
    raw = meta.get('annotations', {}).get('k3s-ops.io/environment-overrides', '')
    if not raw:
        result.setdefault('metadata', {}).setdefault('annotations', {}).pop('k3s-ops.io/environment-overrides', None)
        return clear_alternate_environment_sources(result)
    policy = json.loads(raw)
    if len(raw) > 65536 or policy.get('version') != 1 or not meta.get('uid') or policy.get('uid') != meta['uid'] or policy.get('namespace') != meta.get('namespace') or policy.get('kind') != current.get('kind', '').lower() or policy.get('name') != meta.get('name') or len(policy.get('variables') or []) > 128:
        raise ValueError('invalid environment override identity')
    template = result['spec']['template']
    containers = {c['name']: c for c in template['spec']['containers']}
    seen = set()
    for item in policy.get('variables') or []:
        name, container = item['name'], item['container']
        identity = (container, name)
        if container not in containers or identity in seen or not name:
            raise ValueError('invalid environment override container or variable')
        seen.add(identity)
        value = item.get('variable', {})
        if not item.get('delete') and value.get('name') != name:
            raise ValueError('invalid environment override value')
        original = containers[container].get('env', [])
        values = []
        inserted = False
        for row in original:
            if row.get('name') != name:
                values.append(row)
            elif not inserted and not item.get('delete'):
                values.append(copy.deepcopy(value))
                inserted = True
        if not inserted and not item.get('delete'):
            values.append(copy.deepcopy(value))
        containers[container]['env'] = values
    for container in containers.values():
        if 'env' in container:
            container['env'] = order_environment_dependencies(container['env'])
    mirrors = json.loads(template.get('metadata', {}).get('annotations', {}).get('k3s-ops.io/environment-init-mirrors', '{}'))
    initializers = {c['name']: c for c in template['spec'].get('initContainers', [])}
    for initial, app in mirrors.items():
        if initial not in initializers or app not in containers:
            raise ValueError('invalid initialization environment mirror')
        for field in ['env', 'envFrom']:
            if field in containers[app]:
                initializers[initial][field] = copy.deepcopy(containers[app][field])
            else:
                initializers[initial].pop(field, None)
    result.setdefault('metadata', {}).setdefault('annotations', {})['k3s-ops.io/environment-overrides'] = raw
    return clear_alternate_environment_sources(result)


def main():
    desired_path, current_path = sys.argv[1:3]
    with open(desired_path) as stream:
        desired = json.load(stream)
    current = None
    if os.path.exists(current_path) and os.path.getsize(current_path):
        with open(current_path) as stream:
            current = json.load(stream)
    merged = merge_environment(desired, current)
    temporary = desired_path + '.environment-next'
    descriptor = os.open(temporary, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(descriptor, 'w') as stream:
        json.dump(merged, stream, separators=(',', ':'))
    os.rename(temporary, desired_path)


if __name__ == '__main__':
    main()
