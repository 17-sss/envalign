import assert from 'node:assert/strict';
import {spawn} from 'node:child_process';
import {existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, symlinkSync, writeFileSync} from 'node:fs';
import {createServer} from 'node:http';
import {tmpdir} from 'node:os';
import {join, resolve} from 'node:path';
import {test} from 'node:test';
import {buildReleaseAssets} from '../scripts/build-release-assets.mjs';
import {
  RELEASE_TARGETS, archiveName, binaryName, ensureBinary, expectedReleaseAssetNames,
  parseChecksums, resolvePlatformTarget, sha256Hex, verifyChecksum,
} from '../scripts/npm-runtime.mjs';
import {assertReleaseAssetsComplete, verifyReleaseAssetChecksums} from '../scripts/verify-release-assets.mjs';

const repositoryRoot = resolve('.');

function isolatedEnv(overrides = {}) {
  const env = {...process.env};
  for (const key of [
    'ENVALIGN_BINARY_PATH',
    'ENVALIGN_CACHE_DIR',
    'ENVALIGN_VENDOR_DIR',
    'ENVALIGN_DOWNLOAD_BASE_URL',
    'ENVALIGN_SKIP_DOWNLOAD',
    'ENVALIGN_FORCE_DOWNLOAD',
    'ENVALIGN_INVOKED_AS',
  ]) {
    delete env[key];
  }
  return {...env, ...overrides};
}

function runNodeAsync(args, env) {
  return new Promise((resolvePromise, reject) => {
    const child = spawn(process.execPath, args, {
      env,
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    let stdout = '';
    let stderr = '';
    child.stdout.setEncoding('utf8');
    child.stderr.setEncoding('utf8');
    child.stdout.on('data', (chunk) => {
      stdout += chunk;
    });
    child.stderr.on('data', (chunk) => {
      stderr += chunk;
    });
    child.on('error', reject);
    child.on('close', (status) => {
      resolvePromise({status, stdout, stderr});
    });
  });
}

function startStaticServer(t, dir) {
  return new Promise((resolvePromise, reject) => {
    const server = createServer((req, res) => {
      const requested = (req.url ?? '/').replace(/^\/+/u, '');
      const targetPath = join(dir, requested);
      res.setHeader('Connection', 'close');
      if (!requested || requested.includes('..') || !existsSync(targetPath)) {
        res.writeHead(404);
        res.end('Not Found');
        return;
      }
      res.writeHead(200);
      res.end(readFileSync(targetPath));
    });
    server.on('error', reject);
    server.listen(0, '127.0.0.1', () => {
      t.after(() => new Promise((closeResolve) => {
        server.close(() => closeResolve());
        server.closeAllConnections?.();
      }));
      const address = server.address();
      resolvePromise(`http://127.0.0.1:${address.port}`);
    });
  });
}

test('platform mapping, archive names and checksum verification', () => {
  assert.deepEqual(resolvePlatformTarget('darwin', 'arm64'), {goos: 'darwin', goarch: 'arm64', ext: 'tar.gz'});
  assert.deepEqual(resolvePlatformTarget('linux', 'x64'), {goos: 'linux', goarch: 'amd64', ext: 'tar.gz'});
  assert.deepEqual(resolvePlatformTarget('win32', 'x64'), {goos: 'windows', goarch: 'amd64', ext: 'zip'});
  assert.throws(() => resolvePlatformTarget('freebsd', 'x64'), /Unsupported platform/u);

  assert.equal(archiveName('0.3.0', {goos: 'darwin', goarch: 'arm64', ext: 'tar.gz'}), 'envalign_0.3.0_darwin_arm64.tar.gz');
  assert.equal(archiveName('0.3.0', {goos: 'windows', goarch: 'amd64', ext: 'zip'}), 'envalign_0.3.0_windows_amd64.zip');
  assert.equal(binaryName({goos: 'windows'}), 'envalign.exe');
  assert.equal(binaryName({goos: 'linux'}), 'envalign');
  assert.equal(expectedReleaseAssetNames('0.3.0').length, RELEASE_TARGETS.length + 1);

  const payload = Buffer.from('envalign-binary-payload');
  const digest = sha256Hex(payload);
  const parsed = parseChecksums(`${digest}  envalign_0.3.0_linux_amd64.tar.gz\n`);
  assert.equal(parsed.get('envalign_0.3.0_linux_amd64.tar.gz'), digest);
  verifyChecksum(payload, digest, 'envalign_0.3.0_linux_amd64.tar.gz');
  assert.throws(
    () => verifyChecksum(Buffer.from('tampered'), digest, 'envalign_0.3.0_linux_amd64.tar.gz'),
    /SHA-256 checksum mismatch/u,
  );
  assert.throws(() => parseChecksums('invalid line'), /Malformed SHA256SUMS/u);
  const altDigest = sha256Hex(Buffer.from('different-payload'));
  assert.throws(
    () => parseChecksums(`${altDigest}  envalign_0.3.0_linux_amd64.tar.gz\n${digest}  envalign_0.3.0_linux_amd64.tar.gz\n`),
    /Duplicate SHA256SUMS entry/u,
  );
  assert.throws(
    () => parseChecksums(`${digest}  envalign_0.3.0_linux_amd64.tar.gz\n${digest}  envalign_0.3.0_linux_amd64.tar.gz\n`),
    /Duplicate SHA256SUMS entry/u,
  );
});

test('ENVALIGN_BINARY_PATH validates the raw filesystem path before canonicalizing', async (t) => {
  const resolved = await ensureBinary({
    version: '0.4.0',
    pkgRoot: repositoryRoot,
    env: isolatedEnv({ENVALIGN_BINARY_PATH: 'package.json'}),
  });
  assert.equal(resolved, realpathSync.native('package.json'));

  // Directory-qualified and non-existent traversal paths must be rejected.
  await assert.rejects(
    ensureBinary({
      version: '0.4.0',
      pkgRoot: repositoryRoot,
      env: isolatedEnv({ENVALIGN_BINARY_PATH: './bin/envalign.js/'}),
    }),
    /ENVALIGN_BINARY_PATH/u,
  );
  await assert.rejects(
    ensureBinary({
      version: '0.4.0',
      pkgRoot: repositoryRoot,
      env: isolatedEnv({ENVALIGN_BINARY_PATH: './missing-dir-does-not-exist/../bin/envalign.js'}),
    }),
    /ENVALIGN_BINARY_PATH/u,
  );

  // Leading or trailing whitespace must not be stripped into a different existing file.
  for (const spaced of ['./bin/envalign.js ', ' ./bin/envalign.js']) {
    await assert.rejects(
      ensureBinary({
        version: '0.4.0',
        pkgRoot: repositoryRoot,
        env: isolatedEnv({ENVALIGN_BINARY_PATH: spaced}),
      }),
      /ENVALIGN_BINARY_PATH/u,
    );
  }

  // Symlinked parent with ".." must follow kernel semantics to the real target file,
  // while a final symlink to a binary must still be rejected.
  const root = mkdtempSync(join(tmpdir(), 'envalign-bin-override-'));
  t.after(() => rmSync(root, {recursive: true, force: true}));
  const realDir = join(root, 'other', 'child');
  mkdirSync(realDir, {recursive: true});
  const realBin = join(root, 'other', 'mybin');
  writeFileSync(realBin, '#!/bin/sh\n');
  const workDir = join(root, 'work');
  mkdirSync(workDir);
  writeFileSync(join(workDir, 'mybin'), '#!/bin/sh\n');
  symlinkSync(realDir, join(workDir, 'link'));
  symlinkSync(realBin, join(workDir, 'bin-link'));

  const resolvedViaLink = await ensureBinary({
    version: '0.4.0',
    pkgRoot: repositoryRoot,
    env: isolatedEnv({ENVALIGN_BINARY_PATH: `${workDir}/link/../mybin`}),
  });
  assert.equal(resolvedViaLink, realpathSync.native(realBin));

  await assert.rejects(
    ensureBinary({
      version: '0.4.0',
      pkgRoot: repositoryRoot,
      env: isolatedEnv({ENVALIGN_BINARY_PATH: join(workDir, 'bin-link')}),
    }),
    /regular file/u,
  );
});

test('release asset gate validates upload state, size, and SHA256SUMS hash integrity', async () => {
  const version = '0.3.0';
  const expected = expectedReleaseAssetNames(version);
  const files = new Map();
  const checksumLines = [];
  for (const target of RELEASE_TARGETS) {
    const name = archiveName(version, target);
    const bytes = Buffer.from(`synthetic-archive-${name}`);
    files.set(name, bytes);
    checksumLines.push(`${sha256Hex(bytes)}  ${name}`);
  }
  const checksumsBuf = Buffer.from(`${checksumLines.join('\n')}\n`);
  files.set('SHA256SUMS', checksumsBuf);

  const completeRelease = {
    draft: false,
    prerelease: false,
    assets: expected.map((name) => ({
      name,
      state: 'uploaded',
      size: files.get(name).length,
      browser_download_url: `https://example.invalid/${name}`,
    })),
  };

  assert.deepEqual(assertReleaseAssetsComplete(completeRelease, version), expected);
  assert.throws(() => assertReleaseAssetsComplete(null, version), /does not exist/u);
  assert.throws(() => assertReleaseAssetsComplete({...completeRelease, draft: true}, version), /stable release/u);
  assert.throws(
    () => assertReleaseAssetsComplete({...completeRelease, assets: completeRelease.assets.slice(1)}, version),
    /SHA256SUMS/u,
  );
  assert.throws(
    () => assertReleaseAssetsComplete({
      ...completeRelease,
      assets: completeRelease.assets.map((asset, i) => (i === 1 ? {...asset, state: 'starter'} : asset)),
    }, version),
    /not uploaded/u,
  );
  assert.throws(
    () => assertReleaseAssetsComplete({
      ...completeRelease,
      assets: completeRelease.assets.map((asset, i) => (i === 1 ? {...asset, size: 0} : asset)),
    }, version),
    /invalid size/u,
  );

  const mockFetch = async (url, options = {}) => {
    assert.equal(options.headers?.authorization, undefined, 'public release verification must not send auth headers');
    const name = url.slice(url.lastIndexOf('/') + 1);
    const bytes = files.get(name);
    if (!bytes) {
      return {ok: false, status: 404, statusText: 'Not Found'};
    }
    return {ok: true, status: 200, arrayBuffer: async () => bytes};
  };

  await verifyReleaseAssetChecksums({release: completeRelease, version, fetchImpl: mockFetch});

  // Public download failure must fail even if an authenticated API URL is present on the asset.
  const privateOnlyRelease = {
    ...completeRelease,
    assets: completeRelease.assets.map((asset) => ({
      ...asset,
      url: `https://api.example.invalid/assets/${asset.name}`,
    })),
  };
  await assert.rejects(
    verifyReleaseAssetChecksums({
      release: privateOnlyRelease,
      version,
      fetchImpl: async (url) => {
        if (url.startsWith('https://api.example.invalid/')) {
          const name = url.slice(url.lastIndexOf('/') + 1);
          return {ok: true, status: 200, arrayBuffer: async () => files.get(name)};
        }
        return {ok: false, status: 404, statusText: 'Not Found'};
      },
    }),
    /Failed to download public asset/u,
  );

  // Duplicate entry in SHA256SUMS (even if the last digest matches) must fail verification.
  const dupChecksums = Buffer.from(
    `${sha256Hex(Buffer.from('wrong'))}  ${archiveName(version, RELEASE_TARGETS[0])}\n${checksumsBuf.toString('utf8')}`,
  );
  const dupFiles = new Map(files);
  dupFiles.set('SHA256SUMS', dupChecksums);
  const dupRelease = {
    ...completeRelease,
    assets: completeRelease.assets.map((asset) => (
      asset.name === 'SHA256SUMS' ? {...asset, size: dupChecksums.length} : asset
    )),
  };
  await assert.rejects(
    verifyReleaseAssetChecksums({
      release: dupRelease,
      version,
      fetchImpl: async (url) => {
        const name = url.slice(url.lastIndexOf('/') + 1);
        return {ok: true, status: 200, arrayBuffer: async () => dupFiles.get(name)};
      },
    }),
    /Duplicate SHA256SUMS entry/u,
  );

  // Corrupt one archive byte while preserving length: must fail SHA-256 verification.
  const firstArchive = archiveName(version, RELEASE_TARGETS[0]);
  const corrupted = Buffer.from(files.get(firstArchive));
  corrupted[0] ^= 0xff;
  files.set(firstArchive, corrupted);
  await assert.rejects(
    verifyReleaseAssetChecksums({release: completeRelease, version, fetchImpl: mockFetch}),
    /SHA-256 checksum mismatch/u,
  );
});

test('end-to-end npm wrapper: build archive, verify SHA256, postinstall, lazy cache download, exit codes and tamper rejection', async (t) => {
  const root = mkdtempSync(join(tmpdir(), 'envalign-npm-e2e-'));
  t.after(() => rmSync(root, {recursive: true, force: true}));

  const pkg = JSON.parse(readFileSync(join(repositoryRoot, 'package.json'), 'utf8'));
  const currentTarget = resolvePlatformTarget();
  const distDir = join(root, 'release-assets');
  const build = buildReleaseAssets({
    version: pkg.version,
    outDir: distDir,
    targets: [currentTarget],
    repoRoot: repositoryRoot,
  });
  assert.equal(build.artifacts.length, 1);
  assert.equal(existsSync(build.checksumsPath), true);

  const baseUrl = await startStaticServer(t, distDir);

  // 1. postinstall installs verified binary into ENVALIGN_VENDOR_DIR
  const vendorDir = join(root, 'vendor');
  const cacheDir = join(root, 'cache-unused');
  const installRun = await runNodeAsync([join(repositoryRoot, 'scripts/install.mjs')], isolatedEnv({
    ENVALIGN_DOWNLOAD_BASE_URL: baseUrl,
    ENVALIGN_FORCE_DOWNLOAD: '1',
    ENVALIGN_VENDOR_DIR: vendorDir,
    ENVALIGN_CACHE_DIR: cacheDir,
  }));
  assert.equal(installRun.status, 0, installRun.stderr);

  // 2. bin/envalign.js runs the installed binary and forwards stdout + exit codes (0 and 1)
  const versionRun = await runNodeAsync([join(repositoryRoot, 'bin/envalign.js'), 'version'], isolatedEnv({
    ENVALIGN_DOWNLOAD_BASE_URL: 'http://127.0.0.1:1', // must NOT download when vendor binary exists
    ENVALIGN_VENDOR_DIR: vendorDir,
    ENVALIGN_CACHE_DIR: cacheDir,
  }));
  assert.equal(versionRun.status, 0, versionRun.stderr);
  assert.equal(versionRun.stdout.trim(), `envalign v${pkg.version}`);

  const helpRun = await runNodeAsync([join(repositoryRoot, 'bin/envalign.js'), '--help'], isolatedEnv({
    ENVALIGN_DOWNLOAD_BASE_URL: 'http://127.0.0.1:1',
    ENVALIGN_VENDOR_DIR: vendorDir,
    ENVALIGN_CACHE_DIR: cacheDir,
  }));
  assert.equal(helpRun.status, 0, helpRun.stderr);
  assert.match(helpRun.stdout, /envalign-cli \[sync\]/u);
  assert.match(helpRun.stdout, /envalign-cli check/u);

  const envFixtureDir = join(root, 'fixture');
  mkdirSync(envFixtureDir);
  writeFileSync(join(envFixtureDir, '.env.example'), 'PORT=3000\nNEW_KEY=abc\n');
  writeFileSync(join(envFixtureDir, '.env'), 'PORT=8080\n');
  const checkRun = await runNodeAsync(
    [join(repositoryRoot, 'bin/envalign.js'), 'check', '--dir', envFixtureDir],
    isolatedEnv({
      ENVALIGN_VENDOR_DIR: vendorDir,
      ENVALIGN_CACHE_DIR: cacheDir,
    }),
  );
  assert.equal(checkRun.status, 1, `expected exit 1 for out-of-sync check, stderr=${checkRun.stderr}`);
  assert.match(checkRun.stdout, /NEW_KEY \(missing\)/u);

  // 3. Lazy download fallback into user cache when postinstall was skipped
  const lazyVendorDir = join(root, 'empty-vendor');
  const lazyCacheDir = join(root, 'lazy-cache');
  const lazyRun = await runNodeAsync([join(repositoryRoot, 'bin/envalign.js'), 'version'], isolatedEnv({
    ENVALIGN_DOWNLOAD_BASE_URL: baseUrl,
    ENVALIGN_VENDOR_DIR: lazyVendorDir,
    ENVALIGN_CACHE_DIR: lazyCacheDir,
  }));
  assert.equal(lazyRun.status, 0, lazyRun.stderr);
  assert.equal(lazyRun.stdout.trim(), `envalign v${pkg.version}`);

  // 4. ENVALIGN_SKIP_DOWNLOAD=1 skips download cleanly even against unreachable URL
  const skipRun = await runNodeAsync([join(repositoryRoot, 'scripts/install.mjs')], isolatedEnv({
    ENVALIGN_SKIP_DOWNLOAD: '1',
    ENVALIGN_FORCE_DOWNLOAD: '1',
    ENVALIGN_DOWNLOAD_BASE_URL: 'http://127.0.0.1:1',
    ENVALIGN_VENDOR_DIR: join(root, 'skip-vendor'),
    ENVALIGN_CACHE_DIR: join(root, 'skip-cache'),
  }));
  assert.equal(skipRun.status, 0, skipRun.stderr);

  // 5. Tampered archive is rejected before extraction even when host user cache exists
  const tamperedDir = join(root, 'tampered-assets');
  mkdirSync(tamperedDir);
  const archiveFile = build.artifacts[0].filename;
  writeFileSync(join(tamperedDir, 'SHA256SUMS'), readFileSync(build.checksumsPath));
  const tamperedBytes = Buffer.from(readFileSync(build.artifacts[0].path));
  tamperedBytes[0] ^= 0xff;
  writeFileSync(join(tamperedDir, archiveFile), tamperedBytes);
  const tamperedUrl = await startStaticServer(t, tamperedDir);
  const tamperedRun = await runNodeAsync([join(repositoryRoot, 'scripts/install.mjs')], isolatedEnv({
    ENVALIGN_DOWNLOAD_BASE_URL: tamperedUrl,
    ENVALIGN_FORCE_DOWNLOAD: '1',
    ENVALIGN_VENDOR_DIR: join(root, 'tampered-vendor'),
    ENVALIGN_CACHE_DIR: join(root, 'tampered-cache'),
  }));
  assert.notEqual(tamperedRun.status, 0);
  assert.match(tamperedRun.stderr, /SHA-256 checksum mismatch/u);
});
