import datetime
import hashlib
import importlib.util
import io
import json
import pathlib
import subprocess
import tarfile
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('updates', pathlib.Path(__file__).with_name('update-manager.py'))
u = importlib.util.module_from_spec(spec)
spec.loader.exec_module(u)

class UpdatesTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.root = pathlib.Path(self.temp.name)
        self.addCleanup(self.temp.cleanup)
        self.key = self.root / 'private.pem'
        self.pub = self.root / 'public.pem'
        subprocess.run(['openssl', 'genpkey', '-algorithm', 'ED25519', '-out', str(self.key)], check=True, capture_output=True)
        subprocess.run(['openssl', 'pkey', '-in', str(self.key), '-pubout', '-out', str(self.pub)], check=True, capture_output=True)
        for name, value in [('BASE', self.root / 'opt'), ('STATE', self.root / 'state'), ('KEY', self.pub), ('IMAGE', self.root / 'image.json')]:
            p = patch.object(u, name, value)
            p.start()
            self.addCleanup(p.stop)
        self.manifest = dict(format=1, repository=u.MANIFEST_REPO, architecture='amd64', tag='test-1', sequence=1, version='Test 1', sha256='a'*64, size=100, asset='miracleos-update-amd64.tar.gz')

    def signature(self, raw):
        message, sig = self.root / 'message', self.root / 'signature'
        message.write_bytes(raw)
        subprocess.run(['openssl', 'pkeyutl', '-sign', '-inkey', str(self.key), '-rawin', '-in', str(message), '-out', str(sig)], check=True, capture_output=True)
        return sig.read_bytes()

    def test_signature_rejects_tampering_and_wrong_release(self):
        raw = json.dumps(self.manifest).encode()
        sig = self.signature(raw)
        self.assertEqual(u.verify_manifest(raw, sig, self.root, 'test-1')['sequence'], 1)
        with self.assertRaises(ValueError): u.verify_manifest(raw+b' ', sig, self.root, 'test-1')
        with self.assertRaises(ValueError): u.verify_manifest(raw, sig, self.root, 'wrong-tag')

    def archive(self, extra=None):
        package = self.root / 'package.tar.gz'
        elf = b'\x7fELF\x02\x01'+b'\x00'*12+b'\x3e\x00'+b'\x00'*20
        with tarfile.open(package, 'w:gz') as archive:
            for name in [*u.COMPONENTS, 'runtime/test.py']:
                data = b'print(1)' if name.startswith('runtime/') else elf
                member = tarfile.TarInfo(name)
                member.size = len(data)
                archive.addfile(member, io.BytesIO(data))
            if extra:
                archive.addfile(extra, io.BytesIO(b'x'*extra.size) if extra.isfile() else None)
        return package

    def test_extract_rejects_escape_symlink_and_duplicates(self):
        for name, kind in [('../outside', tarfile.REGTYPE), ('luna-browser', tarfile.SYMTYPE), ('luna-browser', tarfile.REGTYPE)]:
            with self.subTest(name=name, kind=kind):
                member = tarfile.TarInfo(name)
                member.type = kind
                member.linkname = '/etc/shadow'
                member.size = 1 if kind == tarfile.REGTYPE else 0
                with tempfile.TemporaryDirectory(dir=self.root) as temp:
                    with self.assertRaises(ValueError): u.unpack(self.archive(member), pathlib.Path(temp))
        self.assertFalse((self.root / 'outside').exists())

    def test_extract_valid_component_set(self):
        output = self.root / 'stage'
        output.mkdir()
        u.unpack(self.archive(), output)
        self.assertTrue((output / 'runtime/test.py').exists())
        self.assertEqual((output / 'luna-browser').stat().st_mode & 0o777, 0o755)

    def test_activation_and_rollback_preserve_version_sets(self):
        old = u.BASE / 'releases/baseline'
        old.mkdir(parents=True)
        u.atomic_json(old / 'release.json', dict(version='Old', sequence=0))
        u.link('releases/baseline', u.BASE / 'current')
        stage = u.BASE / 'releases/staging'
        stage.mkdir()
        stage.chmod(0o700)
        with patch.object(u, 'bootstrap'):
            u.activate(stage, self.manifest)
        self.assertEqual(u.installed()['sequence'], 1)
        self.assertEqual((u.BASE / 'releases/1').stat().st_mode & 0o777, 0o755)
        self.assertTrue(old.exists())
        u.rollback()
        self.assertEqual(u.installed()['sequence'], 0)
        self.assertFalse(u.read_json(u.STATE / 'config.json')['enabled'])
        self.assertTrue((u.BASE / 'releases/1').exists())

    def test_manual_apply_downloads_verifies_and_activates_release(self):
        bundle = self.archive()
        content = bundle.read_bytes()
        manifest = {**self.manifest, 'size': len(content), 'sha256': hashlib.sha256(content).hexdigest()}
        raw = json.dumps(manifest).encode()
        sig = self.signature(raw)
        release = [{
            'tag_name': manifest['tag'],
            'published_at': '2020-01-31T12:00:00Z',
            'assets': [{'name': n} for n in ('miracleos-update.json', 'miracleos-update.json.sig', manifest['asset'])],
        }]
        old = u.BASE / 'releases/baseline'
        old.mkdir(parents=True)
        u.atomic_json(old / 'release.json', {'version': 'Old', 'sequence': 0})
        u.link('releases/baseline', u.BASE / 'current')

        def download(url, limit, output=None):
            if '/releases?' in url:
                return json.dumps(release).encode()
            if url.endswith('.json.sig'):
                return sig
            if url.endswith('.json'):
                return raw
            self.assertTrue(url.endswith('/' + manifest['asset']))
            self.assertEqual(limit, len(content))
            output.write(content)

        u.atomic_json(u.STATE / 'config.json', {'enabled': False})
        with patch.object(u, 'fetch', download), patch.object(u, 'bootstrap'):
            u.check(apply=True, automatic=False)
        self.assertEqual(u.installed()['sequence'], manifest['sequence'])
        status = u.read_json(u.STATE / 'status.json')
        self.assertEqual(status['state'], 'installed')
        self.assertEqual(status['available_since'], '')
        self.assertFalse(status['automatic'])
        self.assertTrue(status['restart_required'])

    def test_bad_download_never_activates(self):
        bundle = self.archive()
        manifest = {**self.manifest, 'size': bundle.stat().st_size}
        raw = json.dumps(manifest).encode()
        sig = self.signature(raw)
        release = [{'tag_name':'test-1', 'assets':[{'name':n} for n in ['miracleos-update.json','miracleos-update.json.sig','miracleos-update-amd64.tar.gz']]}]
        def download(url, limit, output=None):
            if '/releases?' in url: return json.dumps(release).encode()
            if url.endswith('.json.sig'): return sig
            if url.endswith('.json'): return raw
            output.write(bundle.read_bytes())
        u.BASE.parent.mkdir(exist_ok=True)
        with patch.object(u, 'fetch', download), patch.object(u, 'activate') as activate:
            with self.assertRaises(ValueError): u.check(apply=True)
            activate.assert_not_called()
        self.assertFalse((u.BASE / 'current').exists())

    def test_older_release_is_not_downloaded(self):
        old = u.BASE / 'current'
        old.mkdir(parents=True)
        u.atomic_json(old / 'release.json', {'version':'New', 'sequence':10})
        raw = json.dumps(self.manifest).encode()
        sig = self.signature(raw)
        release = [{'tag_name':'test-1', 'assets':[{'name':n} for n in ['miracleos-update.json','miracleos-update.json.sig','miracleos-update-amd64.tar.gz']]}]
        def download(url, limit, output=None):
            if '/releases?' in url: return json.dumps(release).encode()
            if url.endswith('.json.sig'): return sig
            if url.endswith('.json'): return raw
            self.fail('Old bundle must not be downloaded')
        with patch.object(u, 'fetch', download): u.check(apply=True)
        self.assertEqual(u.installed()['sequence'], 10)

    def test_fresh_iso_never_downloads_an_older_update(self):
        u.atomic_json(u.IMAGE, {'version': 'ISO 20261027', 'sequence': 2026102701})
        self.assertFalse((u.BASE / 'current').exists())
        raw = json.dumps(self.manifest).encode()
        sig = self.signature(raw)
        release = [{'tag_name': 'test-1', 'assets': [{'name': n} for n in ['miracleos-update.json', 'miracleos-update.json.sig', 'miracleos-update-amd64.tar.gz']]}]
        def download(url, limit, output=None):
            if '/releases?' in url: return json.dumps(release).encode()
            if url.endswith('.json.sig'): return sig
            if url.endswith('.json'): return raw
            self.fail('Older bundle must not replace a fresh ISO')
        with patch.object(u, 'fetch', download): u.check(apply=True)
        self.assertEqual(u.installed()['sequence'], 2026102701)

    def fake_releases(self, versions):
        releases, manifests = [], {}
        names = ('miracleos-update.json', 'miracleos-update.json.sig', 'miracleos-update-amd64.tar.gz')
        for sequence, published, valid in versions:
            tag = f'test-{sequence}'
            releases.append({'tag_name': tag, 'published_at': published, 'assets': [{'name': name} for name in names]})
            raw = json.dumps({**self.manifest, 'tag': tag, 'sequence': sequence, 'version': f'Test {sequence}'}).encode()
            manifests[tag] = (raw, self.signature(raw) if valid else b'0' * 64)

        def fetch(url, limit, output=None):
            if '/releases?' in url:
                self.assertIn('api.github.com/repos/fcore247/miracleos/', url)
                return json.dumps(releases).encode()
            self.assertIn('github.com/fcore247/miracleos/', url)
            _, tag, name = url.rsplit('/', 2)
            if name in names[:2]:
                return manifests[tag][names.index(name)]
            self.fail('A check-only operation must not download a component bundle')
        return fetch

    def test_paused_auto_still_finds_verified_backlog_and_does_not_install(self):
        u.atomic_json(u.IMAGE, {'version': 'Currently installed', 'sequence': 2})
        u.atomic_json(u.STATE / 'config.json', {'enabled': False})
        releases = [
            (1, '2019-01-01T00:00:00Z', True),
            (3, '2020-01-31T12:00:00Z', True),
            (4, '2020-02-25T15:00:00+02:00', True),
        ]
        with patch.object(u, 'fetch', self.fake_releases(releases)):
            u.check(apply=True, automatic=True)
        status = u.read_json(u.STATE / 'status.json')
        self.assertEqual(status['state'], 'available')
        self.assertEqual(status['available'], 'Test 4')
        self.assertEqual(status['available_since'], '2020-01-31T12:00:00+00:00')
        self.assertEqual(status['installed_sequence'], 2)
        self.assertFalse(status['automatic'])
        self.assertFalse((u.BASE / 'current').exists())

        with patch.object(u, 'fetch', self.fake_releases(releases[:1])):
            u.check()
        status = u.read_json(u.STATE / 'status.json')
        self.assertEqual(status['state'], 'current')
        self.assertEqual(status['available_since'], '')

    def test_invalid_signature_never_sets_pending_timestamp(self):
        with patch.object(u, 'fetch', self.fake_releases([(2, '2020-01-31T12:00:00Z', False)])):
            with self.assertRaisesRegex(ValueError, 'Signatur'):
                u.check()
        self.assertFalse(u.read_json(u.STATE / 'status.json').get('available_since'))

    def test_missing_invalid_or_future_dates_do_not_trigger_premature_reminders(self):
        now = datetime.datetime(2020, 3, 1, tzinfo=datetime.timezone.utc)
        for value in (None, '', 'not-a-date', '2020-02-01T12:00:00', '2120-01-01T00:00:00Z'):
            with self.subTest(value=value):
                self.assertIsNone(u.release_timestamp(value, now))
        self.assertEqual(u.release_timestamp('2020-02-01T12:00:00+01:00', now).isoformat(),
                         '2020-02-01T11:00:00+00:00')

if __name__ == '__main__': unittest.main()
