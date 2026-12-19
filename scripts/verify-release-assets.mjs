import {resolve} from 'node:path';
import {fileURLToPath, pathToFileURL} from 'node:url';
import {GitHubApiClient} from './github-api.mjs';
import {
  RELEASE_TARGETS, archiveName, expectedReleaseAssetNames, parseChecksums, verifyChecksum,
} from './npm-runtime.mjs';
import {formatTag, parseTagVersion, parseVersion} from './release-versioning.mjs';

const repositoryRoot = fileURLToPath(new URL('..', import.meta.url));

function option(args, name) {
  const index = args.indexOf(name);
  const value = args[index + 1];
  if (index === -1 || !value || value.startsWith('--')) {
    throw new Error(`Missing ${name}`);
  }
  return value;
}

export function assertReleaseAssetsComplete(release, version) {
  const tag = formatTag(version);
  if (!release) {
    throw new Error(`GitHub Release ${tag} does not exist yet`);
  }
  if (release.draft || release.prerelease) {
    throw new Error(`GitHub Release ${tag} must be a published stable release`);
  }
  const byName = new Map();
  for (const asset of release.assets ?? []) {
    if (byName.has(asset.name)) {
      throw new Error(`GitHub Release ${tag} has duplicate asset ${asset.name}`);
    }
    byName.set(asset.name, asset);
  }
  const expected = expectedReleaseAssetNames(version);
  const missing = expected.filter((name) => !byName.has(name));
  if (missing.length > 0) {
    throw new Error(`GitHub Release ${tag} is missing required assets: ${missing.join(', ')}`);
  }
  for (const name of expected) {
    const asset = byName.get(name);
    if (asset.state !== 'uploaded') {
      throw new Error(`GitHub Release ${tag} asset ${name} is not uploaded (state=${asset.state ?? 'unknown'})`);
    }
    if (typeof asset.size !== 'number' || asset.size <= 0) {
      throw new Error(`GitHub Release ${tag} asset ${name} has invalid size (${asset.size ?? 'unknown'})`);
    }
  }
  return expected;
}

async function fetchReleaseAsset(asset, version, fetchImpl, authToken) {
  const headers = {'user-agent': `envalign-release-verify/${version}`};
  if (asset.browser_download_url) {
    const response = await fetchImpl(asset.browser_download_url, {redirect: 'follow', headers});
    if (response.ok) {
      return Buffer.from(await response.arrayBuffer());
    }
    if (!authToken || !asset.url) {
      throw new Error(`Failed to download ${asset.name} from ${asset.browser_download_url}: HTTP ${response.status} ${response.statusText}`);
    }
  }
  if (asset.url) {
    const apiHeaders = {
      ...headers,
      accept: 'application/octet-stream',
      ...(authToken ? {authorization: `Bearer ${authToken}`} : {}),
    };
    const response = await fetchImpl(asset.url, {redirect: 'follow', headers: apiHeaders});
    if (!response.ok) {
      throw new Error(`Failed to download ${asset.name} via API: HTTP ${response.status} ${response.statusText}`);
    }
    return Buffer.from(await response.arrayBuffer());
  }
  throw new Error(`GitHub Release asset ${asset.name} has no download URL`);
}

export async function verifyReleaseAssetChecksums({
  release,
  version,
  fetchImpl = fetch,
  authToken = process.env.GH_TOKEN || process.env.GITHUB_TOKEN || '',
}) {
  const expected = assertReleaseAssetsComplete(release, version);
  const byName = new Map((release.assets ?? []).map((asset) => [asset.name, asset]));

  const checksumsAsset = byName.get('SHA256SUMS');
  const checksumsBuf = await fetchReleaseAsset(checksumsAsset, version, fetchImpl, authToken);
  if (checksumsBuf.length !== checksumsAsset.size) {
    throw new Error(`SHA256SUMS size mismatch: expected ${checksumsAsset.size} bytes, got ${checksumsBuf.length}`);
  }
  const checksums = parseChecksums(checksumsBuf.toString('utf8'));

  const expectedArchives = RELEASE_TARGETS.map((target) => archiveName(version, target));
  for (const filename of expectedArchives) {
    const expectedHex = checksums.get(filename);
    if (!expectedHex) {
      throw new Error(`SHA256SUMS is missing checksum entry for ${filename}`);
    }
    const asset = byName.get(filename);
    const bytes = await fetchReleaseAsset(asset, version, fetchImpl, authToken);
    if (bytes.length !== asset.size) {
      throw new Error(`Asset ${filename} size mismatch: expected ${asset.size} bytes, got ${bytes.length}`);
    }
    verifyChecksum(bytes, expectedHex, filename);
  }

  return expected;
}

export async function main(args = process.argv.slice(2)) {
  const rawTag = option(args, '--tag');
  const version = parseTagVersion(rawTag);
  if (!version) {
    throw new Error(`Invalid release tag: ${rawTag} (expected vX.Y.Z)`);
  }
  parseVersion(version);

  const client = new GitHubApiClient({repositoryRoot});
  client.verifyRepository();
  const release = await client.getReleaseByTag(rawTag);
  const verified = await verifyReleaseAssetChecksums({release, version});
  console.log(`Verified ${verified.length} GitHub Release assets and SHA256SUMS hashes for ${rawTag}.`);
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  main().catch((error) => {
    console.error(error.message);
    process.exitCode = 1;
  });
}
