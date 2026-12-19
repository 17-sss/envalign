import {execFileSync} from 'node:child_process';
import {copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join, resolve} from 'node:path';
import {fileURLToPath, pathToFileURL} from 'node:url';
import {
  RELEASE_TARGETS, archiveName, binaryName, resolvePlatformTarget, sha256Hex,
} from './npm-runtime.mjs';
import {parseVersion, parseVersionFile} from './release-versioning.mjs';

const repositoryRoot = fileURLToPath(new URL('..', import.meta.url));

function option(args, name, fallback = null) {
  const index = args.indexOf(name);
  if (index === -1) {
    return fallback;
  }
  const value = args[index + 1];
  if (!value || value.startsWith('--')) {
    throw new Error(`Missing value for ${name}`);
  }
  return value;
}

export function buildReleaseAssets({
  version,
  outDir,
  targets = RELEASE_TARGETS,
  repoRoot = repositoryRoot,
}) {
  parseVersion(version);
  const resolvedOutDir = resolve(repoRoot, outDir);
  mkdirSync(resolvedOutDir, {recursive: true});

  const stagingRoot = mkdtempSync(join(tmpdir(), 'envalign-release-build-'));
  const checksumLines = [];
  const artifacts = [];

  try {
    for (const target of targets) {
      const stageDir = join(stagingRoot, `${target.goos}_${target.goarch}`);
      mkdirSync(stageDir, {recursive: true});

      const binFile = binaryName(target);
      const binOutPath = join(stageDir, binFile);
      const ldflags = `-s -w -X github.com/17-sss/envalign.BuildVersion=${version}`;

      execFileSync(
        'go',
        ['build', '-trimpath', `-ldflags=${ldflags}`, '-o', binOutPath, './cmd/envalign'],
        {
          cwd: repoRoot,
          env: {
            ...process.env,
            CGO_ENABLED: '0',
            GOOS: target.goos,
            GOARCH: target.goarch,
          },
          stdio: ['ignore', 'pipe', 'pipe'],
        },
      );

      copyFileSync(join(repoRoot, 'LICENSE'), join(stageDir, 'LICENSE'));
      copyFileSync(join(repoRoot, 'README.md'), join(stageDir, 'README.md'));

      const filename = archiveName(version, target);
      const archivePath = join(resolvedOutDir, filename);
      rmSync(archivePath, {force: true});

      if (target.ext === 'tar.gz') {
        execFileSync('tar', ['-czf', archivePath, '-C', stageDir, binFile, 'LICENSE', 'README.md'], {
          stdio: ['ignore', 'pipe', 'pipe'],
        });
      } else if (target.ext === 'zip') {
        execFileSync('zip', ['-q', '-X', archivePath, binFile, 'LICENSE', 'README.md'], {
          cwd: stageDir,
          stdio: ['ignore', 'pipe', 'pipe'],
        });
      } else {
        throw new Error(`Unsupported archive extension: ${target.ext}`);
      }

      const digest = sha256Hex(readFileSync(archivePath));
      checksumLines.push(`${digest}  ${filename}`);
      artifacts.push({filename, path: archivePath, sha256: digest, target});
    }

    checksumLines.sort((left, right) => left.slice(66).localeCompare(right.slice(66)));
    const checksumsPath = join(resolvedOutDir, 'SHA256SUMS');
    writeFileSync(checksumsPath, `${checksumLines.join('\n')}\n`);

    return {
      version,
      outDir: resolvedOutDir,
      checksumsPath,
      artifacts,
    };
  } finally {
    rmSync(stagingRoot, {recursive: true, force: true});
  }
}

export function main(args = process.argv.slice(2)) {
  const defaultVersion = parseVersionFile(readFileSync(join(repositoryRoot, 'VERSION'), 'utf8'));
  const version = option(args, '--version', defaultVersion);
  const outDir = option(args, '--out-dir', 'dist/release');
  const currentOnly = args.includes('--current-only');
  const targets = currentOnly ? [resolvePlatformTarget()] : RELEASE_TARGETS;

  const result = buildReleaseAssets({version, outDir, targets});
  for (const artifact of result.artifacts) {
    console.log(`${artifact.sha256}  ${artifact.filename}`);
  }
  console.log(`Built ${result.artifacts.length} release archive(s) and SHA256SUMS in ${result.outDir}`);
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  try {
    main();
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
