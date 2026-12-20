import {execFileSync} from 'node:child_process';
import {createHash, timingSafeEqual} from 'node:crypto';
import {
  accessSync, chmodSync, constants as fsConstants, existsSync, lstatSync,
  mkdirSync, mkdtempSync, realpathSync, renameSync, rmSync, writeFileSync,
} from 'node:fs';
import {homedir} from 'node:os';
import {dirname, join} from 'node:path';

export const GITHUB_REPOSITORY = '17-sss/envalign';

export const RELEASE_TARGETS = Object.freeze([
  Object.freeze({goos: 'darwin', goarch: 'amd64', ext: 'tar.gz'}),
  Object.freeze({goos: 'darwin', goarch: 'arm64', ext: 'tar.gz'}),
  Object.freeze({goos: 'linux', goarch: 'amd64', ext: 'tar.gz'}),
  Object.freeze({goos: 'linux', goarch: 'arm64', ext: 'tar.gz'}),
  Object.freeze({goos: 'windows', goarch: 'amd64', ext: 'zip'}),
  Object.freeze({goos: 'windows', goarch: 'arm64', ext: 'zip'}),
]);

const PLATFORM_MAP = {
  darwin: 'darwin',
  linux: 'linux',
  win32: 'windows',
};

const ARCH_MAP = {
  x64: 'amd64',
  arm64: 'arm64',
};

export function resolvePlatformTarget(platform = process.platform, arch = process.arch) {
  const goos = PLATFORM_MAP[platform];
  const goarch = ARCH_MAP[arch];
  const target = RELEASE_TARGETS.find((entry) => entry.goos === goos && entry.goarch === goarch);
  if (!target) {
    const supported = RELEASE_TARGETS.map((entry) => `${entry.goos}/${entry.goarch}`).join(', ');
    throw new Error(
      `Unsupported platform ${platform}/${arch}. Supported prebuilt targets: ${supported}. ` +
      'You can install from source with: go install github.com/17-sss/envalign/cmd/envalign@latest',
    );
  }
  return target;
}

export function archiveName(version, target) {
  return `envalign_${version}_${target.goos}_${target.goarch}.${target.ext}`;
}

export function binaryName(target) {
  return target.goos === 'windows' ? 'envalign.exe' : 'envalign';
}

export function expectedReleaseAssetNames(version) {
  return ['SHA256SUMS', ...RELEASE_TARGETS.map((target) => archiveName(version, target))];
}

export function releaseBaseUrl(version, env = process.env) {
  const override = env.ENVALIGN_DOWNLOAD_BASE_URL?.trim();
  const base = override || `https://github.com/${GITHUB_REPOSITORY}/releases/download/v${version}`;
  return base.replace(/\/+$/u, '');
}

export function parseChecksums(raw) {
  const map = new Map();
  for (const line of raw.split(/\r?\n/u)) {
    const trimmed = line.trim();
    if (!trimmed) {
      continue;
    }
    const match = /^([0-9a-fA-F]{64})\s+\*?(.+)$/u.exec(trimmed);
    if (!match) {
      throw new Error(`Malformed SHA256SUMS line: ${trimmed}`);
    }
    const filename = match[2].trim();
    if (map.has(filename)) {
      throw new Error(`Duplicate SHA256SUMS entry for ${filename}`);
    }
    map.set(filename, match[1].toLowerCase());
  }
  return map;
}

export function sha256Hex(buffer) {
  return createHash('sha256').update(buffer).digest('hex');
}

export function verifyChecksum(buffer, expectedHex, filename) {
  if (typeof expectedHex !== 'string' || !/^[0-9a-fA-F]{64}$/u.test(expectedHex)) {
    throw new Error(`Missing or invalid SHA-256 entry for ${filename}`);
  }
  const actualHex = sha256Hex(buffer);
  const expectedBuf = Buffer.from(expectedHex.toLowerCase(), 'utf8');
  const actualBuf = Buffer.from(actualHex, 'utf8');
  if (!timingSafeEqual(expectedBuf, actualBuf)) {
    throw new Error(
      `SHA-256 checksum mismatch for ${filename}: expected ${expectedHex.toLowerCase()}, got ${actualHex}`,
    );
  }
}

export function vendorBinaryPath(pkgRoot, version, target, env = process.env) {
  const vendorRoot = env.ENVALIGN_VENDOR_DIR?.trim() || join(pkgRoot, 'vendor');
  return join(vendorRoot, `v${version}`, `${target.goos}_${target.goarch}`, binaryName(target));
}

export function cacheBinaryPath(version, target, env = process.env, platform = process.platform) {
  let cacheRoot = env.ENVALIGN_CACHE_DIR?.trim();
  if (!cacheRoot) {
    if (platform === 'win32') {
      cacheRoot = join(env.LOCALAPPDATA || join(homedir(), 'AppData', 'Local'), 'envalign', 'Cache');
    } else if (platform === 'darwin') {
      cacheRoot = join(env.XDG_CACHE_HOME || join(homedir(), 'Library', 'Caches'), 'envalign');
    } else {
      cacheRoot = join(env.XDG_CACHE_HOME || join(homedir(), '.cache'), 'envalign');
    }
  }
  return join(cacheRoot, `v${version}`, `${target.goos}_${target.goarch}`, binaryName(target));
}

function isRegularFile(filePath) {
  try {
    return lstatSync(filePath).isFile();
  } catch {
    return false;
  }
}

function canWriteLocation(filePath) {
  let current = dirname(filePath);
  while (!existsSync(current)) {
    const parent = dirname(current);
    if (parent === current) {
      return false;
    }
    current = parent;
  }
  try {
    accessSync(current, fsConstants.W_OK);
    return true;
  } catch {
    return false;
  }
}

async function fetchBuffer(url, version, fetchImpl) {
  const response = await fetchImpl(url, {
    redirect: 'follow',
    headers: {
      'user-agent': `envalign-npm/${version}`,
    },
  });
  if (!response.ok) {
    throw new Error(`Failed to download ${url}: HTTP ${response.status} ${response.statusText}`);
  }
  return Buffer.from(await response.arrayBuffer());
}

export function extractArchive(archivePath, extractDir, target, platform = process.platform) {
  if (target.ext === 'tar.gz') {
    execFileSync('tar', ['-xzf', archivePath, '-C', extractDir], {stdio: 'pipe'});
    return;
  }
  if (target.ext === 'zip') {
    if (platform === 'win32') {
      try {
        execFileSync('tar', ['-xf', archivePath, '-C', extractDir], {stdio: 'pipe'});
        return;
      } catch {
        execFileSync(
          'powershell',
          [
            '-NoProfile',
            '-NonInteractive',
            '-Command',
            'Expand-Archive -LiteralPath $env:ENVALIGN_ZIP -DestinationPath $env:ENVALIGN_DEST -Force',
          ],
          {
            stdio: 'pipe',
            env: {
              ...process.env,
              ENVALIGN_ZIP: archivePath,
              ENVALIGN_DEST: extractDir,
            },
          },
        );
        return;
      }
    }
    execFileSync('unzip', ['-q', '-o', archivePath, '-d', extractDir], {stdio: 'pipe'});
    return;
  }
  throw new Error(`Unsupported archive extension: ${target.ext}`);
}

export async function downloadBinary({
  version,
  target,
  destinationPath,
  env = process.env,
  platform = process.platform,
  fetchImpl = fetch,
}) {
  const baseUrl = releaseBaseUrl(version, env);
  const filename = archiveName(version, target);

  const checksumsRaw = (await fetchBuffer(`${baseUrl}/SHA256SUMS`, version, fetchImpl)).toString('utf8');
  const checksums = parseChecksums(checksumsRaw);
  const expectedChecksum = checksums.get(filename);
  if (!expectedChecksum) {
    throw new Error(`SHA256SUMS at ${baseUrl}/SHA256SUMS does not contain an entry for ${filename}`);
  }

  const archiveBytes = await fetchBuffer(`${baseUrl}/${filename}`, version, fetchImpl);
  verifyChecksum(archiveBytes, expectedChecksum, filename);

  const destDir = dirname(destinationPath);
  mkdirSync(destDir, {recursive: true});
  const tempRoot = mkdtempSync(join(destDir, '.envalign-install-'));
  try {
    const archivePath = join(tempRoot, filename);
    const extractDir = join(tempRoot, 'extract');
    mkdirSync(extractDir, {recursive: true});
    writeFileSync(archivePath, archiveBytes);
    extractArchive(archivePath, extractDir, target, platform);

    const extractedBinary = join(extractDir, binaryName(target));
    if (!isRegularFile(extractedBinary)) {
      throw new Error(`Archive ${filename} did not contain expected binary ${binaryName(target)}`);
    }
    if (platform !== 'win32') {
      chmodSync(extractedBinary, 0o755);
    }

    try {
      renameSync(extractedBinary, destinationPath);
    } catch (error) {
      if (!isRegularFile(destinationPath)) {
        throw error;
      }
    }
    return destinationPath;
  } finally {
    rmSync(tempRoot, {recursive: true, force: true});
  }
}

export async function ensureBinary({
  version,
  pkgRoot,
  preferVendor = false,
  env = process.env,
  platform = process.platform,
  arch = process.arch,
  fetchImpl = fetch,
}) {
  const overridePath = env.ENVALIGN_BINARY_PATH;
  if (typeof overridePath === 'string' && overridePath.trim() !== '') {
    let stat;
    try {
      stat = lstatSync(overridePath);
    } catch {
      throw new Error(`ENVALIGN_BINARY_PATH does not point to an existing file: ${overridePath}`);
    }
    if (!stat.isFile()) {
      throw new Error(`ENVALIGN_BINARY_PATH does not point to a regular file: ${overridePath}`);
    }
    return realpathSync.native(overridePath);
  }

  const target = resolvePlatformTarget(platform, arch);
  const vendorPath = vendorBinaryPath(pkgRoot, version, target, env);
  if (isRegularFile(vendorPath)) {
    return vendorPath;
  }

  const cachePath = cacheBinaryPath(version, target, env, platform);
  if (isRegularFile(cachePath)) {
    return cachePath;
  }

  const destinationPath = preferVendor && canWriteLocation(vendorPath) ? vendorPath : cachePath;
  return downloadBinary({
    version,
    target,
    destinationPath,
    env,
    platform,
    fetchImpl,
  });
}
