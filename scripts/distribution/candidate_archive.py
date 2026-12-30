"""Stream qualified OCI blobs into dual-format Docker load archives, without a daemon."""
import io
import json
import re
from pathlib import Path
import sys
import tarfile

from bundle_archive import ImageStream, prepare


def archive_image(path, layout, platform, alias, digest):
    def name(identity):
        if not re.fullmatch('sha256:[a-f0-9]{64}', identity):
            raise ValueError('invalid OCI blob digest')
        return 'blobs/sha256/' + identity.removeprefix('sha256:')

    with tarfile.open(path, 'x') as archive:
        def add(filename, data):
            content = json.dumps(data).encode()
            info = tarfile.TarInfo(filename)
            info.size = len(content)
            archive.addfile(info, io.BytesIO(content))

        child = json.loads((layout / name(digest)).read_bytes())
        os, arch = platform.split('/')
        files = set()
        for layer in child['layers']:
            if (layout / name(layer['digest'])).stat().st_size != layer['size']:
                raise ValueError('layer size mismatch')
        for identity in [digest, child['config']['digest'], *(layer['digest'] for layer in child['layers'])]:
            filename = name(identity)
            if filename in files:
                continue
            files.add(filename)
            info = tarfile.TarInfo(filename)
            info.size = (layout / filename).stat().st_size
            with (layout / filename).open('rb') as source:
                stream = ImageStream(source, None)
                archive.addfile(info, stream)
                if 'sha256:' + stream.sha.hexdigest() != identity:
                    raise ValueError(f'{filename}: layer digest mismatch')
        add('oci-layout', {'imageLayoutVersion': '1.0.0'})
        add('index.json', {'schemaVersion': 2, 'mediaType': 'application/vnd.oci.image.index.v1+json',
                           'manifests': [{'digest': digest, 'size': (layout / name(digest)).stat().st_size,
                                          'mediaType': child.get('mediaType', 'application/vnd.oci.image.manifest.v1+json'),
                                          'platform': {'os': os, 'architecture': arch},
                                          'annotations': {'io.containerd.image.name': 'docker.io/' + alias,
                                                          'org.opencontainers.image.ref.name': alias.split(':')[1]}}]})
        add('manifest.json', [{'Config': name(child['config']['digest']), 'RepoTags': [alias],
                                'Layers': [name(layer['digest']) for layer in child['layers']]}])


request = json.load(sys.stdin)
folder = Path(request['dir'])
folder.mkdir()
target = request['platform']
rows = []
for service, item in request['services'].items():
    image = request['manifest']['images'][service]
    archive_image(folder / f'{service}.tar', Path(request['images'][service]['layout']), target, item['alias'], item['digest'])
    rows.append([target, service, item['alias'], item['id'], '-', item['digest'], image['indexDigest']])
prepare({'imagesDir': str(folder), 'rows': rows})
