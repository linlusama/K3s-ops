#!/bin/sh
set -eu
umask 077

config_dir=${K3SOPS_CONFIG_DIR:-/config}

case "${1:-server}" in
  init)
    shift
    mkdir -p "$config_dir"
    for name in environments.seed servicecatalog; do
      if [ ! -e "$config_dir/$name.yaml" ]; then
        cp "/usr/share/k3s-ops/$name.example.yaml" "$config_dir/$name.yaml"
      fi
    done
    exec k3s-ops-passwd -out "$config_dir/accounts.yaml" "$@"
    ;;
  import-kubeconfig)
    mkdir -p "$config_dir"
    pending=$(mktemp "$config_dir/.kubeconfig.XXXXXX")
    trap 'rm -f "$pending"' EXIT
    cat > "$pending"
    if [ ! -s "$pending" ]; then
      echo "Pass a kubeconfig on standard input." >&2
      exit 1
    fi
    mv "$pending" "$config_dir/kubeconfig"
    ;;
  server)
    shift
    if [ -z "${K3SOPS_KUBECONFIG:-${KUBECONFIG:-}}" ] && [ -f "$config_dir/kubeconfig" ]; then
      export K3SOPS_KUBECONFIG="$config_dir/kubeconfig"
    fi
    export K3SOPS_DISABLE_SECRET_METADATA="${K3SOPS_DISABLE_SECRET_METADATA:-true}"
    exec k3s-ops-server "$@"
    ;;
  *)
    exec "$@"
    ;;
esac
