#!/bin/sh
set +x
set -eu
umask 077
unset CDPATH
root=$(cd -P "$(dirname "$0")" && pwd)
die() { printf 'Simulsys: %s\n' "$1" >&2; exit 1; }

# Compose gives process variables priority over --env-file. Never silently
# inherit another project's identity, authentication or transport settings.
for key in $(env | sed -n 's/^\([A-Za-z_][A-Za-z0-9_]*\)=.*/\1/p'); do
    case $key in
        COMPOSE_PROJECT_NAME|COMPOSE_FILE|COMPOSE_ENV_FILES|COMPOSE_PROFILES|DOCKER_DEFAULT_PLATFORM|POSTGRES_*|INTERNAL_DATA_BASE_URL|SIMULSYS_CONFIG_DIR|SIMULSYS_ROLE|SIMULSYS_VERSION|SIMULSYS_BOOTSTRAP_*|SIMULSYS_ENROLLMENT_TOKEN|SIMULSYS_DATA_TOKEN_SECRET|SIMULSYS_PANEL_ADDR|SIMULSYS_REMOTE*|SIMULSYS_TLS_DIR|SIMULSYS_MTLS_DIR|SIMULSYS_TLS_SERVER_NAME|SIMULSYS_CONTROL_PORT|SIMULSYS_DATA_PORT|SIMULSYS_CA_*)
            die "Unset conflicting environment variable $key and rerun." ;;
    esac
done

role=standalone action=init config=$root/config explicit=no config_only=no tls=no
bind= host= control=2078 data=2081 import_dir= mtls_dir= profile= secret_mode=
while [ "$#" -gt 0 ]; do
    case $1 in
        --config-only) config_only=yes ;;
        --tls) tls=yes ;;
        --ask-password|--password-stdin|--token-stdin)
            [ -z "$secret_mode" ] || die 'Choose a single secret input option.'
            secret_mode=$1 ;;
        --role|--action|--config-dir|--bind|--host|--control-port|--data-port|--import-dir|--mtls-dir|--profile)
            [ -n "${2:-}" ] || die "Missing value for $1"
            case $1 in
                --role) role=$2 ;;
                --action) action=$2 ;;
                --config-dir) config=$2; explicit=yes ;;
                --bind) bind=$2 ;;
                --host) host=$2 ;;
                --control-port) control=$2 ;;
                --data-port) data=$2 ;;
                --import-dir) import_dir=$2 ;;
                --mtls-dir) mtls_dir=$2 ;;
                --profile) profile=$2 ;;
            esac
            shift ;;
        *) die 'Unknown option. Use --role standalone|panel|node; never pass a secret as an argument.' ;;
    esac
    shift
done
case $role in standalone|panel|node) ;; *) die 'Expected --role standalone|panel|node.' ;; esac
case $action in init|remote|renew|check|export|token|mtls) ;; *) die 'Expected --action init|remote|renew|check|export|token|mtls.' ;; esac
if [ "$action" = mtls ] && [ -z "$mtls_dir" ]; then die 'Specify --mtls-dir for client authentication.'; fi
for path in "$root/.env" "$root/$role/.env"; do
    [ ! -e "$path" ] || die 'Remove conflicting .env; this bundle uses deployment.env.'
done
case $config in /*) ;; *) config=$PWD/$config ;; esac
marker=$root/.simulsys-id
id= remote=false
[ ! -L "$config" ] && [ ! -L "$marker" ] || die 'Use a private directory and regular identity files, not links.'
if [ -e "$config" ]; then
    config=$(cd -P "$config" && pwd) || die 'Expected a dedicated --config-dir.'
    if [ -e "$config/.writer" ]; then
        die 'Check that no writer is running before removing .writer; restore any partial configuration from backup.'
    fi

    if [ -n "$(ls -A "$config")" ]; then
        for name in deployment.id deployment.env; do
            [ -f "$config/$name" ] && [ ! -L "$config/$name" ] || die "Restore the original $name before starting; do not replace existing volumes."
        done
        id=$(cat "$config/deployment.id")
        printf '%s\n' "$id" | grep -Eq '^simulsys-[a-f0-9]{24}$' && [ "${#id}" = 33 ] &&
            grep -Fxq "COMPOSE_PROJECT_NAME=$id" "$config/deployment.env" || die 'Deployment identity conflict; restore matching deployment.id and deployment.env.'
        grep -Fxq "SIMULSYS_ROLE=$role" "$config/deployment.env" || die 'Role conflict; use the original --role and --config-dir.'
        if [ "$explicit" = no ] && { [ ! -f "$marker" ] || [ "$(cat "$marker")" != "$id $config" ]; }; then
            die 'Unbound deployment; pass the original --config-dir explicitly to reuse it.'
        fi
        if grep -Fxq SIMULSYS_REMOTE=true "$config/deployment.env"; then remote=true; fi
    fi
fi
if [ -z "$id" ]; then
    if [ "$action" != init ] || { [ -f "$marker" ] && [ "$config" = "$root/config" ]; }; then
        die 'Restore the original deployment.id and deployment.env or pass the original --config-dir.'
    fi
fi

if [ "$role" = node ] && [ -z "$id" ] && [ -z "$profile" ]; then
    die 'A new Judge Node needs a trusted --profile node-profile.json from Panel.'
fi
if { [ "$role" = panel ] && [ -z "$id" ]; } || [ "$action" = remote ]; then
    [ -n "$bind" ] || die 'Specify --bind with the private IP of this Panel host.'
fi
if [ -n "$profile" ]; then
    [ "$role:$action" = node:init ] && [ -f "$profile" ] || die 'Use --profile with an existing file and --role node.'
    case $profile in /*) ;; *) profile=$PWD/$profile ;; esac
fi
if [ -n "$bind" ]; then
    case $role:$action in node:*|*:renew|*:check|*:export|*:token|*:mtls) die 'Use --bind on Panel during init or remote.' ;; esac
elif [ -n "$host" ] || [ "$control:$data" != 2078:2081 ]; then
    die 'Remote settings require --bind.'
fi
if [ -n "$import_dir" ]; then
    [ -n "$bind" ] || [ "$action" = renew ] || die 'Use --import-dir with --bind or renew.'
    import_dir=$(cd -P "$import_dir" && pwd) || die 'Check --import-dir.'
fi
if [ -n "$mtls_dir" ]; then
    case $action in init|remote|mtls) ;; *) die 'Use --mtls-dir during init, remote or mtls.' ;; esac
    [ "$role" = node ] || [ -n "$bind" ] || [ "$remote" = true ] || die 'mTLS requires remote access.'
    mtls_dir=$(cd -P "$mtls_dir" && pwd) || die 'Check --mtls-dir.'
    mtls_files=client-ca.crt
    if [ "$role" != panel ]; then mtls_files="$mtls_files client.crt client.key"; fi
    for name in $mtls_files; do
        [ -f "$mtls_dir/$name" ] && [ ! -L "$mtls_dir/$name" ] || die "Provide a regular $name in --mtls-dir."
    done
fi
case "$config$import_dir$mtls_dir$profile" in *','*|*'"'*) die 'Use paths without commas or double quotes for Docker bind mounts.' ;; esac
if [ "$role" = node ] && [ "$tls" = yes ]; then die 'Web TLS requires Panel.'; fi
case $secret_mode in
    --ask-password|--password-stdin)
        [ "$action" = init ] && [ -z "$id" ] && [ "$role" != node ] || die 'Only set the admin password during the first Panel installation.' ;;
    --token-stdin)
        [ "$action" = token ] || { [ "$role" = node ] && [ -z "$id" ]; } || die 'Use --action token to replace the Enrollment Token.' ;;
esac

ports=
port() {
    case $1 in ''|0*|*[!0-9]*|??????*) die 'Use numeric host ports in 1-65535.' ;; esac
    [ "$1" -le 65535 ] || die 'Use numeric host ports in 1-65535.'
    case " $ports " in *" $1 "*) die "Host port conflict on $1; choose distinct published ports." ;; esac
    ports="$ports $1"
}
if [ "$role" != node ]; then
    port "${SIMULSYS_HTTP_PORT:-2077}"
    port "${SIMULSYS_PANEL_OPS_PORT:-2079}"
    if [ "$tls" = yes ]; then port "${SIMULSYS_TLS_HTTP_PORT:-80}"; port "${SIMULSYS_TLS_HTTPS_PORT:-443}"; fi
    if [ -n "$bind" ]; then port "$control"; port "$data"
    elif [ "$remote" = true ]; then
        port "$(sed -n 's/^SIMULSYS_CONTROL_PORT=//p' "$config/deployment.env")"
        port "$(sed -n 's/^SIMULSYS_DATA_PORT=//p' "$config/deployment.env")"
    fi
fi
if [ "$role" != panel ]; then port "${SIMULSYS_NODE_OPS_PORT:-2080}"; fi

# Only the Alpha version is needed from release.json. The build emits a
# separate, whitespace-delimited inventory so no JSON tool or eval is needed.
invalid='Invalid image inventory; verify the bundle checksum and extract a fresh copy.'
version=$(sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\(v[0-9.]*-alpha\.[0-9]*\)".*/\1/p' "$root/release.json")
printf '%s\n' "$version" | grep -Eq '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)-alpha\.(0|[1-9][0-9]*)$' || die "$invalid"
inventory=$(LC_ALL=C awk -v version="$version" '
function digest(s) { return length(s)==71 && s ~ /^sha256:[0-9a-f]+$/ }
{
    if (NF!=7 || $1 !~ /^linux\/(amd64|arm64)$/ || $2 !~ /^(panel|postgres|judge-node|go-judge|caddy)$/ ||
        seen[$1,$2]++ || !digest($4) || !digest($6) || !digest($7)) exit 1
    count[$1]++
    if (NR==1) online=($5=="-")
    if (online!=($5=="-")) exit 1
    if (!online) {
        if (!digest("sha256:" $5) || $3!="simulsys-offline/" $2 ":" version "-" substr($1,7)) exit 1
    } else {
        if ($2=="postgres" || $2=="caddy") {
            split($3,parts,/[:@]/)
            if (parts[2] !~ /^[0-9]+(\.[0-9]+)*-alpine$/ || $3!="docker.io/library/" $2 ":" parts[2] "@" $7) exit 1
        } else if ($3!="ghcr.io/badnuker/simulsys/" $2 ":" version "@" $7) exit 1
        if ($2 in refs && refs[$2]!=$3) exit 1
        refs[$2]=$3
    }
    print $1,$2,$3,$4,$5,$6,$7
}
END {
    if (!NR || (!online && NR!=5)) exit 1
    for (p in count) if (count[p]!=5) exit 1
}' "$root/images.txt") || die "$invalid"
if [ -n "$id" ]; then
    grep -Fxq "SIMULSYS_VERSION=$version" "$config/deployment.env" || die 'Version conflict; restore the matching bundle.'
fi

# Existing deployments can own the listeners themselves. Compose performs
# the authoritative bind (including UDP and remote Docker contexts).
if [ -z "$id" ] && [ -r /proc/net/tcp ]; then
    busy=$(awk -v ports="$ports" '
        BEGIN { n=split(ports,a," "); for(i=1;i<=n;i++) want[sprintf("%04X",a[i])]=a[i] }
        $4=="0A" { split($2,endpoint,":"); if (endpoint[2] in want) {print want[endpoint[2]]; exit} }
    ' /proc/net/tcp*)
    [ -z "$busy" ] || die "Host port $busy is in use; free it or configure another port."
fi

engine='Use a running Linux Docker Engine 26+ with Compose 2.35+ and access to the Docker socket.'
info=$(docker info --format '{{.OSType}}/{{.Architecture}} {{.CgroupVersion}} {{.MemoryLimit}}') || die "$engine"
case ${info%% *} in
    linux/x86_64|linux/amd64) platform=linux/amd64 ;;
    linux/aarch64|linux/arm64) platform=linux/arm64 ;;
    *) die "$engine Unsupported architecture." ;;
esac
printf '%s\n' "$inventory" | grep -q "^$platform " || die "Wrong architecture; get a bundle supporting $platform."
if [ "$role" != panel ] && [ "${info#* }" != '2 true' ]; then
    die 'Judge Node needs cgroup v2 with memory limits enabled; use a supported Linux engine.'
fi
api=$(docker version --format '{{.Server.APIVersion}}') || die "$engine"
compose_version=$(docker compose version --short) || die "$engine"
version_at_least() {
    printf '%s\n' "${1#v}" | awk -F. -v major="$2" -v minor="$3" 'NF>=2 && ($1+0>major || ($1+0==major && $2+0>=minor)) {ok=1} END {exit !ok}'
}
version_at_least "$api" 1 45 && version_at_least "$compose_version" 2 35 || die "$engine"

# The helper writes as the invoking user. Keep the private TLS generation
# directories closed but the individual service bind mounts readable.
protect_config() {
    if [ -n "$(find "$config" -type l -print)" ]; then die 'Restore configuration files without symbolic links.'; fi
    chmod 700 "$config"
    for file in "$config"/deployment.* "$config"/ca-*/ca.key; do
        if [ -f "$file" ]; then chmod 600 "$file"; fi
    done
    for dir in "$config"/ca-* "$config"/tls-* "$config"/mtls-*; do
        if [ -d "$dir" ]; then chmod 700 "$dir"; fi
    done
}
if [ -n "$id" ]; then protect_config; fi

# Project names do not depend on directory names. Never infer an identity
# from Docker or let Compose adopt an unrelated same-named volume.
if [ -z "$id" ]; then
    if [ "$explicit" = no ]; then
        others=$(docker volume ls --filter 'name=^simulsys-[a-f0-9]{24}_' --format '{{.Name}}') || die "$engine"
        [ -z "$others" ] || die 'Existing deployment volumes found. Pass the original --config-dir to reuse them, or explicitly choose an empty directory for a separate deployment.'
    fi
else
    volumes=$(docker volume ls --filter "name=^${id}_" --format '{{.Name}}') || die "$engine"
    required=simulsys_plugins
    if [ "$role" != panel ]; then required="simulsys_node_work $required"; fi
    if [ "$role" != node ]; then required="simulsys_pgdata simulsys_storage $required"; fi
    started=$config/deployment.started
    if [ -e "$started" ]; then
        [ ! -L "$started" ] && [ "$(cat "$started")" = "$id" ] || die 'Deployment identity conflict; restore the matching snapshot.'
    fi
    if [ -e "$started" ] || [ -n "$volumes" ]; then
        for volume in $required; do
            printf '%s\n' "$volumes" | grep -Fxq "${id}_$volume" || die "Restore the missing volume ${id}_$volume from the matching snapshot."
        done
    fi
    for volume in $volumes; do
        owner=$(docker volume inspect --format '{{index .Labels "com.docker.compose.project"}} {{index .Labels "com.docker.compose.volume"}}' "$volume") || die "$engine"
        [ "$owner" = "$id ${volume#*_}" ] || die "Volume identity conflict: restore the matching volume $volume."
    done
fi

selected() {
    case $role:$1 in
        node:panel|node:postgres|node:caddy|panel:go-judge|panel:judge-node) return 1 ;;
        standalone:caddy) [ "$tls" = yes ] || [ "$remote" = true ] || [ -n "$bind" ] ;;
        *) return 0 ;;
    esac
}
# Check all required archives before loading any of them. Online refs always
# include the immutable index; the registry tag alone is never sufficient.
while read -r arch service ref image hash child index; do
    [ "$arch" = "$platform" ] && selected "$service" && [ "$hash" != - ] || continue
    archive=$root/images/$service.tar
    [ -f "$archive" ] && [ ! -L "$archive" ] || die "Missing $service archive; verify the offline ZIP."
    actual=$(sha256sum < "$archive") || die "Cannot checksum $service archive."
    [ "${actual%% *}" = "$hash" ] || die "Checksum mismatch for $service; replace the damaged offline ZIP."
done <<EOF
$inventory
EOF
image_matches() {
    metadata=$(docker image inspect --format '{{.Os}}/{{.Architecture}} {{.Id}}' "$ref" 2>/dev/null) || return 1
    case $metadata in "$platform $image"|"$platform $child"|"$platform $index") return 0 ;; *) return 1 ;; esac
}
while read -r arch service ref image hash child index; do
    [ "$arch" = "$platform" ] && selected "$service" || continue
    if ! image_matches; then
        if [ "$hash" = - ]; then
            docker pull --platform "$platform" "$ref" </dev/null || die "Cannot pull $service; check registry access or use the offline ZIP."
        else
            docker image load --input "$root/images/$service.tar" </dev/null || die "Cannot import $service; verify the offline ZIP."
        fi
        image_matches || die "Wrong image identity or architecture for $service; restore the matching release."
    fi
    case $role:$service in node:judge-node|panel:panel|standalone:panel) helper=$ref ;; esac
done <<EOF
$inventory
EOF

if [ -z "$id" ]; then
    mkdir -p "$config" || die 'Cannot create the private configuration directory.'
    config=$(cd -P "$config" && pwd)
    [ -z "$(ls -A "$config")" ] || die 'Configuration changed during image preparation; rerun with the original --config-dir.'
    protect_config
fi

set -- "$action" --dir /config
if [ -n "$id" ]; then set -- "$@" --id "$id"; fi
case $action in init|check) set -- "$@" --role "$role" --version "$version" ;; esac
if [ -n "$bind" ]; then
    set -- "$@" --bind "$bind" --control-port "$control" --data-port "$data"
    if [ -n "$host" ]; then set -- "$@" --host "$host"; fi
fi
if [ -n "$profile" ]; then set -- "$@" --profile /input/node-profile.json; fi
if [ -n "$import_dir" ]; then set -- "$@" --import-dir /input; fi
if [ -n "$mtls_dir" ]; then set -- "$@" --mtls-dir /mtls; fi
case $secret_mode in --ask-password|--password-stdin) set -- "$@" --password-stdin ;; esac
set -- "$helper" "$@"
if [ -n "$profile" ]; then set -- --mount "type=bind,src=$profile,dst=/input/node-profile.json,readonly" "$@"; fi
if [ -n "$import_dir" ]; then set -- --mount "type=bind,src=$import_dir,dst=/input,readonly" "$@"; fi
if [ -n "$mtls_dir" ]; then
    for name in $mtls_files; do
        set -- --mount "type=bind,src=$mtls_dir/$name,dst=/mtls/$name,readonly" "$@"
    done
fi
set -- run -i --rm --pull never --network none --read-only --cap-drop ALL --security-opt no-new-privileges \
    --user "$(id -u):$(id -g)" --mount "type=bind,src=$config,dst=/config" \
    --entrypoint /usr/local/bin/simulsys-deploy "$@"
run_helper() { docker "$@" || die 'Configuration failed; keep existing volumes and restore the matching files if damaged.'; }
if [ "$action" = token ] || { [ "$role" = node ] && [ -z "$id" ]; }; then
    [ "$role" != panel ] || die 'Panel-only deployments cannot replace a node token.'
    prompt='15-minute Enrollment Token from Panel'
elif [ "$secret_mode" = --ask-password ]; then
    prompt='Initial admin password'
else
    prompt=
fi
case $secret_mode in
    --password-stdin|--token-stdin)
        [ ! -t 0 ] || die 'Pipe the secret on stdin, or use the hidden interactive prompt.'
        run_helper "$@" ;;
    *)
        if [ -n "$prompt" ]; then
            [ -t 0 ] || die 'Use a terminal for hidden input, or pipe one line with --token-stdin or --password-stdin.'
            saved=$(stty -g)
            trap 'stty "$saved"' EXIT
            trap 'exit 1' HUP INT TERM
            printf '%s: ' "$prompt" >&2
            stty -echo
            unset secret
            IFS= read -r secret
            stty "$saved"
            trap - EXIT HUP INT TERM
            printf '\n' >&2
            run_helper "$@" <<EOF
$secret
EOF
            unset secret
        else
            run_helper "$@" </dev/null
        fi ;;
esac

id=$(cat "$config/deployment.id")
if [ "$config" = "$root/config" ]; then
    (set -C; printf '%s %s\n' "$id" "$config" > "$marker.$$") && mv -f "$marker.$$" "$marker" || die 'Cannot bind this bundle; rerun with explicit --config-dir.'
fi
printf 'Configuration: %s\n' "$config"
if [ "$action" = export ]; then printf 'Node Connection Profile: %s/node-profile.json\n' "$config"; fi
export SIMULSYS_CONFIG_DIR=$config
file=$root/$role/compose.yaml
if grep -q '^SIMULSYS_MTLS_DIR=' "$config/deployment.env"; then
    file=$root/$role/compose.mtls.yaml
elif [ "$role" = standalone ] && grep -Fxq SIMULSYS_REMOTE=true "$config/deployment.env"; then
    file=$root/standalone/compose.remote.yaml
fi
set -- compose --env-file "$config/deployment.env" --project-name "$id" -f "$file"
if [ "$tls" = yes ]; then set -- "$@" --profile tls; fi
images=$(docker "$@" config --images 2>/dev/null) || die 'Invalid Compose settings. Check ports, binds, subnet and the matching deployment.env.'
for ref in $images; do
    printf '%s\n' "$inventory" | awk -v arch="$platform" -v ref="$ref" '$1==arch && $3==ref {ok=1} END {exit !ok}' || die 'Compose image conflict; extract a matching bundle.'
done
if [ "$config_only" = yes ] || [ "$action" = check ] || [ "$action" = export ]; then exit 0; fi
# Reserve the full volume set before a service can write data. A failed create
# with no volumes remains retryable; partial sets are rejected above.
if [ ! -e "$config/deployment.started" ]; then
    docker "$@" create --no-build --pull never || die 'Cannot create deployment; check Compose settings and keep existing volumes.'
    printf '%s\n' "$id" > "$config/deployment.started"
fi
docker "$@" up --detach --no-build --pull never --wait --wait-timeout 180 ||
    die 'Services not ready. Check port/subnet conflicts, sandbox cgroup permissions and Panel connectivity. For an expired Enrollment Token, issue a new one and rerun with --action token. Keep volumes and configuration.'
printf 'Deployment %s is ready.\n' "$id"
