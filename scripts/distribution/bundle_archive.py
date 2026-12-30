"""Build-side streaming archive I/O for bundle.mjs (Python standard library)."""

from contextlib import nullcontext
import hashlib
import json
from pathlib import Path
import re
import sys
import tarfile
from tempfile import TemporaryDirectory
import zipfile


ENTRYPOINTS = {'init.sh', 'init.ps1', 'README.md', 'LICENSE', 'THIRD-PARTY-NOTICES.md'}
REQUIRED = ENTRYPOINTS | {'standalone/compose.remote.yaml'}
OPTIONAL = set()
for role in ('standalone', 'panel', 'node'):
    REQUIRED.update((f'{role}/compose.yaml', f'{role}/compose.mtls.yaml', f'{role}/.env.example'))
    if role != 'node':
        REQUIRED.add(f'{role}/Caddyfile')
        OPTIONAL.update((f'{role}/Caddyfile.remote', f'{role}/Caddyfile.data'))


def check_size(path):
    if path.stat().st_size >= 2 ** 31:
        raise ValueError(f'{path.name} must be smaller than 2 GiB')


def digest(path):
    check_size(path)
    sha = hashlib.sha256()
    with path.open('rb') as source:
        for chunk in iter(lambda: source.read(1024 * 1024), b''):
            sha.update(chunk)
    return sha.hexdigest()


def runtime(stage):
    files = {}
    for name in REQUIRED | OPTIONAL:
        path = stage / name
        if name in OPTIONAL and not path.exists():
            continue
        if path.is_symlink() or path.parent.is_symlink() or not path.is_file():
            raise ValueError(f'Missing or unsafe runtime file: {name}')
        files[name] = path.read_bytes().replace(b'\r\n', b'\n')
    return files


def inventory(plan):
    return ''.join(' '.join(row) + '\n' for row in plan['rows']).encode()


class ImageStream:
    """Hash the exact bytes scanned by tarfile, including trailing padding."""

    def __init__(self, source, output):
        self.source = source
        self.output = output
        self.sha = hashlib.sha256()

    def read(self, size):
        data = self.source.read(size)
        self.sha.update(data)
        if self.output:
            self.output.write(data)
        return data


def scan_image(source, row, output=None):
    platform, service, alias, config_id = row[:4]
    stream = ImageStream(source, output)
    config_hash = config_id.removeprefix('sha256:')
    manifest = config = config_path = None
    files = set()
    with tarfile.open(fileobj=stream, mode='r|', bufsize=1024 * 1024) as archive:
        for part in archive:
            if part.isdir():
                continue
            if not part.isfile() or part.name in files:
                raise ValueError(f'{service}: unexpected archive member {part.name}')
            files.add(part.name)
            if part.name == 'manifest.json':
                manifest = json.load(archive.extractfile(part))
            elif part.name in (f'{config_hash}.json', f'blobs/sha256/{config_hash}'):
                data = archive.extractfile(part).read()
                if hashlib.sha256(data).hexdigest() != config_hash:
                    raise ValueError(f'{service}: wrong image config digest')
                config = json.loads(data)
                config_path = part.name
    if not config or not manifest or len(manifest) != 1 or manifest[0]['Config'] != config_path:
        raise ValueError(f'{service}: expected one image with config ID {config_id}')
    if f"{config['os']}/{config['architecture']}" != platform:
        raise ValueError(f'{service}: expected platform {platform}')
    if manifest[0]['RepoTags'] not in ([alias], ['docker.io/' + alias]):
        raise ValueError(f'{service}: expected only the offline alias {alias}')
    layers = manifest[0]['Layers']
    if not files.issuperset(layers) or len(layers) != len(config['rootfs']['diff_ids']):
        raise ValueError(f'{service}: incomplete image layers')
    while stream.read(1024 * 1024):
        pass
    row[4] = stream.sha.hexdigest()


def prepare(plan):
    folder = Path(plan['imagesDir'])
    for row in plan['rows']:
        with (folder / f'{row[1]}.tar').open('rb') as source:
            scan_image(source, row)
    (folder / 'images.txt').write_bytes(inventory(plan))


# The generator emits JSON Compose; also support one literal scalar per line
# for hand-staged YAML. No shell, environment or Compose variable expansion.
FIELD = re.compile(r'''(?m)(?:^|[,{])\s*["']?(image|pull_policy|build)["']?\s*:\s*["']?([^\s,"'}]*)''')


def compose(files, plan, *, render):
    for name in ENTRYPOINTS:
        if not files[name].strip():
            raise ValueError(f'Empty runtime file: {name}')
    result = files.copy()
    policy = 'never' if 'target' in plan else 'missing'
    for name, content in files.items():
        if not name.endswith('.yaml'):
            continue
        role = name.split('/')[0]
        images = plan['roles'][role]
        text = content.decode('utf-8')
        for extra in ('Caddyfile.remote', 'Caddyfile.data'):
            if extra in text and f'{role}/{extra}' not in files:
                raise ValueError(f'{name}: missing {extra}')
        fields = FIELD.findall(text)
        refs = [v for k, v in fields if k == 'image']
        policies = [v for k, v in fields if k == 'pull_policy']
        markers = {f'@@IMAGE:{s}@@': ref for s, ref in images.items()}
        if set(refs) != (set(markers) if render else set(images.values())) or any(k == 'build' for k, _ in fields):
            raise ValueError(f'{name}: expected only the release images for {role}')
        if policies != ['@@PULL_POLICY@@' if render else policy] * len(refs):
            raise ValueError(f'{name}: expected one pinned pull_policy per service')
        if render:
            for marker, ref in markers.items():
                text = text.replace(marker, ref)
            text = text.replace('@@PULL_POLICY@@', policy)
        else:
            # Normalize only the two variable fields to compare all runtime inputs.
            values = {ref: marker for marker, ref in markers.items()}
            values[policy] = '@@PULL_POLICY@@'
            text = FIELD.sub(lambda match: match[0][:-len(match[2])] + values[match[2]], text)
        result[name] = text.encode()
    return result


def entry(name):
    info = zipfile.ZipInfo(name)
    info.create_system = 3
    info.external_attr = (0o100755 if name == 'init.sh' else 0o100644) << 16
    info.compress_type = zipfile.ZIP_DEFLATED
    return info


def write_zip(path, plan, files):
    with zipfile.ZipFile(path, 'w') as archive:
        if 'target' in plan:
            folder = Path(plan['imagesDir'])
            for row in plan['rows']:
                name = f'{row[1]}.tar'
                with (folder / name).open('rb') as source, archive.open(
                    entry('images/' + name), 'w', force_zip64=True
                ) as target:
                    scan_image(source, row, target)
            if inventory(plan) != (folder / 'images.txt').read_bytes():
                raise ValueError(f"{plan['target']}: prepared image inventory mismatch")
        for name, content in sorted(compose(files, plan, render=True).items()):
            archive.writestr(entry(name), content)
        archive.writestr(entry('images.txt'), inventory(plan))


def create(request):
    files = runtime(Path(request['stage']))
    files['release.json'] = request['release'].encode()
    out = Path(request['out'])
    out.mkdir(parents=True, exist_ok=True)
    with TemporaryDirectory(dir=out) as work:
        temp = Path(work)
        (temp / 'release.json').write_bytes(files['release.json'])
        sums = [f"{digest(temp / 'release.json')}  release.json\n"]
        for plan in request['bundles']:
            path = temp / plan['name']
            write_zip(path, plan, files)
            sums.append(f'{digest(path)}  {path.name}\n')
        for path in temp.iterdir():
            path.replace(out / path.name)
        (temp / 'SHA256SUMS').write_bytes(''.join(sums).encode())
        (temp / 'SHA256SUMS').replace(out / 'SHA256SUMS')


def verify_zip(path, plan, release, out=None):
    with zipfile.ZipFile(path) as archive:
        images = {f'images/{row[1]}.tar': row for row in plan['rows']} if 'target' in plan else {}
        required = REQUIRED | {'release.json', 'images.txt'} | images.keys()
        names = set(archive.namelist())
        if len(names) != len(archive.infolist()) or not required <= names <= required | OPTIONAL:
            raise ValueError(f'{path.name}: unexpected, duplicate or missing bundle entries')
        if (archive.getinfo('init.sh').external_attr >> 16) & 0o777 != 0o755:
            raise ValueError(f'{path.name}: expected executable init.sh')
        if archive.read('release.json') != release:
            raise ValueError(f'{path.name}: release.json mismatch')
        if out:
            out.mkdir()
            if images:
                (out / 'images').mkdir()
        for name, row in images.items():
            with archive.open(name) as source, ((out / name).open('xb') if out else nullcontext()) as target:
                scan_image(source, row, target)
        if archive.read('images.txt') != inventory(plan):
            raise ValueError(f'{path.name}: inventory mismatch')
        files = {name: archive.read(name) for name in names & (REQUIRED | OPTIONAL)}
        normalized = compose(files, plan, render=False)
        if out:
            for name, data in {**files, 'release.json': release, 'images.txt': inventory(plan)}.items():
                target = out / name
                target.parent.mkdir(exist_ok=True)
                target.write_bytes(data)
        return normalized


def verify(request):
    out = Path(request['out'])
    release = request['release'].encode()
    sums = out / 'SHA256SUMS'
    check_size(sums)
    checksums = {}
    for line in sums.read_text(encoding='ascii').splitlines():
        match = re.fullmatch(r'([a-f0-9]{64}) [ *]([\w-][\w.-]*)', line)
        if not match or match[2] in checksums:
            raise ValueError('Invalid or duplicate asset checksum')
        checksums[match[2]] = match[1]
    for name in ['release.json', *(plan['name'] for plan in request['bundles'])]:
        if name not in checksums:
            raise ValueError(f'{name}: missing checksum')
    for name, expected in checksums.items():
        if digest(out / name) != expected:
            raise ValueError(f'{name}: checksum mismatch')
    if (out / 'release.json').read_bytes() != release:
        raise ValueError('release.json mismatch')
    baseline = None
    for plan in request['bundles']:
        files = verify_zip(out / plan['name'], plan, release)
        if baseline is not None and baseline != files:
            raise ValueError(f"{plan['name']}: runtime files differ from online bundle")
        baseline = files


if __name__ == '__main__':
    try:
        request = json.load(sys.stdin.buffer)
        if request['command'] == 'metadata':
            path = Path(request['zip'])
            check_size(path)
            with zipfile.ZipFile(path) as archive:
                print(json.dumps({'release': archive.read('release.json').decode(),
                                  'offline': any(n.startswith('images/') for n in archive.namelist())}))
        elif request['command'] == 'extract':
            verify_zip(Path(request['zip']), request['bundle'], request['release'].encode(), Path(request['out']))
        elif request['command'] == 'prepare':
            prepare(request['bundle'])
        elif request['command'] == 'create':
            create(request)
        else:
            verify(request)
    except (OSError, ValueError, KeyError, TypeError, tarfile.TarError, zipfile.BadZipFile) as error:
        sys.exit(str(error))
