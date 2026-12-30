"""Source selection without a real network, user credentials or Docker images."""
import hashlib
import importlib.util
import io
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch


def module(name):
    spec = importlib.util.spec_from_file_location(name, Path(__file__).with_name(name + '.py'))
    instance = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(instance)
    return instance


releases = module('latest-release-runtime')
network = module('build-network')
data = b'sample data'
digest = hashlib.sha256(data).hexdigest()


def fixture(root, rc, sha='sha256:' + digest):
    tag = f'v0.1.19.0-RC{rc}'
    name = f'aide-{tag}-full-linux-arm64.zip'
    return dict(tag_name=tag, created_at='2026-11-12', published_at='2026-11-12',
                assets=[dict(name=name, browser_download_url=f'{root}{tag}/{name}', digest=sha)])


class DownloadTests(unittest.TestCase):
    def select(self, mirror, upstream, second=()):
        mapping = {releases.ATOMGIT_API: mirror, releases.API: upstream, releases.GITEE_API: second}
        with patch.object(releases, 'release_index', side_effect=mapping.__getitem__) as fetch:
            result = releases.latest_full('arm64')
        expected = [releases.API] if result[3][0].startswith(releases.GITHUB_DOWNLOAD) else [releases.API, releases.ATOMGIT_API]
        if result[3][0].startswith(releases.GITEE_DOWNLOAD):
            expected.append(releases.GITEE_API)
        self.assertEqual([call.args[0] for call in fetch.call_args_list], expected)
        return result

    def test_exact_asset_may_reuse_upstream_digest(self):
        domestic = fixture(releases.ATOMGIT_DOWNLOAD, 10, None)
        upstream = fixture(releases.GITHUB_DOWNLOAD, 10)
        tag, name, sha, urls = self.select([domestic], [upstream])
        self.assertEqual(tag, upstream['tag_name'])
        self.assertEqual(sha, digest)
        self.assertEqual(urls, [r['assets'][0]['browser_download_url'] for r in (upstream, domestic, fixture(releases.GITEE_DOWNLOAD, 10))])
        self.assertTrue(all(url.endswith('/' + name) for url in urls))
        with self.assertRaises(ValueError):
            self.select([domestic], [])

    def test_mirror_lag_offline_foreign_and_digest_conflict(self):
        upstream = fixture(releases.GITHUB_DOWNLOAD, 10)
        mirror = fixture(releases.ATOMGIT_DOWNLOAD, 6)
        self.assertTrue(self.select([mirror], [])[3][0].startswith(releases.ATOMGIT_DOWNLOAD))
        for invalid in [mirror, fixture(releases.ATOMGIT_DOWNLOAD, 15), fixture('https://invalid.example/', 11),
                        fixture(releases.ATOMGIT_DOWNLOAD, 10, 'sha256:' + '0'*64)]:
            tag, name, sha, urls = self.select([invalid], [upstream])
            self.assertEqual(sha, digest)
            self.assertEqual(urls, [root + tag + '/' + name for root in (releases.GITHUB_DOWNLOAD, releases.ATOMGIT_DOWNLOAD, releases.GITEE_DOWNLOAD)])
        with self.assertRaises(ValueError):
            self.select([fixture('https://invalid.example/', 11)], [])

    def test_gitee_after_both_sources_fail(self):
        second = fixture(releases.GITEE_DOWNLOAD, 6)
        tag, name, _, urls = self.select([], [], [second])
        self.assertEqual(urls, [releases.GITEE_DOWNLOAD + tag + '/' + name])
        first = fixture(releases.ATOMGIT_DOWNLOAD, 6)
        self.assertEqual(self.select([first], [], [second])[3], [first['assets'][0]['browser_download_url'], *urls])

    def test_release_partial_is_never_promoted_on_failure(self):
        with tempfile.TemporaryDirectory() as d:
            path = Path(d) / 'package.zip'
            path.write_bytes(b'prior')
            with patch.object(releases, 'request', side_effect=[TimeoutError(), io.BytesIO(b'broken')]):
                with self.assertRaises(ValueError):
                    releases.download_package(['github', 'atomgit'], path, digest)
            self.assertEqual(list(path.parent.iterdir()), [path])
            self.assertEqual(path.read_bytes(), b'prior')
            with patch.object(releases, 'request', side_effect=[io.BytesIO(b'bad'), io.BytesIO(data)]):
                releases.download_package(['github', 'atomgit'], path, digest)
            self.assertEqual(path.read_bytes(), data)

    def test_binary_download_probes_fastest_then_checks_bytes(self):
        urls = ['https://official.example/sdk', 'https://mirror.example/sdk']
        calls = []

        def response(req, timeout):
            self.assertLess(timeout, 30)
            calls.append(req.full_url)
            buf = io.BytesIO(data if req.full_url == urls[0] else b'corrupt')
            buf.geturl = lambda: req.full_url
            return buf

        def probe(kind, url):
            return {'seconds': 0.1 if url == urls[1] else 0.2}

        with tempfile.TemporaryDirectory() as d, patch.object(network, 'probe', side_effect=probe), \
                patch.object(network.urllib.request, 'urlopen', side_effect=response):
            path = Path(d) / 'sdk'
            with patch.dict(os.environ, AIDE_CN_SOURCE_FALLBACK='1'):
                network.download_pinned(urls, path, digest, 'zip')
            self.assertEqual(calls, urls[::-1])
            self.assertEqual(path.read_bytes(), data)
            calls.clear()
            with patch.dict(os.environ, AIDE_CN_SOURCE_FALLBACK='0'):
                network.download_pinned(urls, path, digest, 'zip')
            self.assertEqual(calls, urls[:1])
            self.assertEqual(list(path.parent.iterdir()), [path])
