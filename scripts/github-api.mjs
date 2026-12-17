import {execFileSync} from 'node:child_process';

export class GitHubApiClient {
  constructor({repositoryRoot, environment = process.env, run = execFileSync}) {
    this.environment = environment;
    this.repositoryRoot = repositoryRoot;
    this.run = run;
    this.repository = null;
  }

  verifyRepository() {
    this.runGh(['auth', 'status'], {stdio: 'ignore'});
    const repository = this.runGh([
      'repo',
      'view',
      '--json',
      'nameWithOwner',
      '--jq',
      '.nameWithOwner',
    ]).trim();
    const actionRepository = this.environment.GITHUB_REPOSITORY;

    if (!repository) {
      throw new Error('unable to resolve the GitHub repository');
    }

    if (actionRepository && repository.toLowerCase() !== actionRepository.toLowerCase()) {
      throw new Error(
        `GitHub repository mismatch: authenticated repository is ${repository}, action repository is ${actionRepository}`,
      );
    }

    this.repository = repository;
    return repository;
  }

  async listLabels(page, perPage) {
    return this.api('GET', `/repos/${this.requireRepository()}/labels?per_page=${perPage}&page=${page}`);
  }

  async createLabel(label) {
    return this.api('POST', `/repos/${this.requireRepository()}/labels`, label);
  }

  async updateLabel(currentName, label) {
    return this.api(
      'PATCH',
      `/repos/${this.requireRepository()}/labels/${encodeURIComponent(currentName)}`,
      {new_name: label.name, color: label.color, description: label.description},
    );
  }

  async getPullRequest(number) {
    return this.api('GET', `/repos/${this.requireRepository()}/pulls/${number}`);
  }

  async getTag(tag) {
    try {
      const result = await this.api(
        'GET',
        `/repos/${this.requireRepository()}/git/ref/tags/${encodeURIComponent(tag)}`,
      );
      return result.object?.sha ?? null;
    } catch (error) {
      if (error instanceof GitHubApiError && error.status === 404) {
        return null;
      }

      throw error;
    }
  }

  async createTag(tag, sha) {
    return this.api('POST', `/repos/${this.requireRepository()}/git/refs`, {
      ref: `refs/tags/${tag}`,
      sha,
    });
  }

  async getReleaseByTag(tag) {
    try {
      return await this.api(
        'GET',
        `/repos/${this.requireRepository()}/releases/tags/${encodeURIComponent(tag)}`,
      );
    } catch (error) {
      if (error instanceof GitHubApiError && error.status === 404) {
        return null;
      }

      throw error;
    }
  }

  async listReleases(page, perPage) {
    return this.api(
      'GET',
      `/repos/${this.requireRepository()}/releases?per_page=${perPage}&page=${page}`,
    );
  }

  async createRelease(release) {
    return this.api('POST', `/repos/${this.requireRepository()}/releases`, release);
  }

  api(method, endpoint, body) {
    const args = ['api', '--method', method, endpoint];
    const options = {encoding: 'utf8'};

    if (body !== undefined) {
      args.push('--input', '-');
      options.input = JSON.stringify(body);
    }

    try {
      const output = this.runGh(args, options);
      return output.trim() ? JSON.parse(output) : null;
    } catch (error) {
      const stderr = String(error?.stderr ?? '');
      const statusMatch = stderr.match(/HTTP (\d{3})/u);
      throw new GitHubApiError(
        `GitHub API ${method} ${endpoint} failed${statusMatch ? ` with HTTP ${statusMatch[1]}` : ''}`,
        statusMatch ? Number(statusMatch[1]) : null,
        {cause: error},
      );
    }
  }

  requireRepository() {
    if (!this.repository) {
      throw new Error('verifyRepository must run before GitHub API requests');
    }

    return this.repository;
  }

  runGh(args, options = {}) {
    return this.run('gh', args, {
      cwd: this.repositoryRoot,
      encoding: 'utf8',
      env: this.environment,
      ...options,
    });
  }
}

export class GitHubApiError extends Error {
  constructor(message, status, options) {
    super(message, options);
    this.name = 'GitHubApiError';
    this.status = status;
  }
}

export async function collectPaginated(fetchPage, {perPage = 100} = {}) {
  const results = [];

  for (let page = 1; ; page += 1) {
    const pageResults = await fetchPage(page, perPage);

    if (!Array.isArray(pageResults)) {
      throw new Error(`GitHub API page ${page} did not return an array`);
    }

    results.push(...pageResults);

    if (pageResults.length < perPage) {
      return results;
    }
  }
}
