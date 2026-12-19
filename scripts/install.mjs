import {existsSync, readFileSync} from 'node:fs';
import {dirname, join} from 'node:path';
import {fileURLToPath} from 'node:url';
import {ensureBinary} from './npm-runtime.mjs';

const pkgRoot = dirname(dirname(fileURLToPath(import.meta.url)));

function isTruthy(value) {
  return value === '1' || value === 'true';
}

async function main() {
  if (isTruthy(process.env.ENVALIGN_SKIP_DOWNLOAD) || process.env.ENVALIGN_BINARY_PATH?.trim()) {
    return;
  }
  // Skip downloading GitHub Release binaries when running inside the Go source checkout.
  if (existsSync(join(pkgRoot, 'go.mod')) && !isTruthy(process.env.ENVALIGN_FORCE_DOWNLOAD)) {
    return;
  }

  const pkg = JSON.parse(readFileSync(join(pkgRoot, 'package.json'), 'utf8'));
  await ensureBinary({
    version: pkg.version,
    pkgRoot,
    preferVendor: true,
  });
}

main().catch((error) => {
  console.error(`envalign postinstall failed: ${error.message}`);
  console.error('Set ENVALIGN_SKIP_DOWNLOAD=1 to skip downloading during install, or ENVALIGN_BINARY_PATH to use a local binary.');
  process.exit(1);
});
