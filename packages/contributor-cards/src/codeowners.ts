const PROBES = [
  'README.md',
  'docs/BRAND.md',
  'packages/ui/src/index.ts',
  'apps/desktop-go/main.go',
  '.github/CODEOWNERS',
];

function globToRegExp(pattern: string): RegExp {
  let re = '';
  for (let i = 0; i < pattern.length; i += 1) {
    if (pattern.startsWith('**', i)) {
      re += '.*';
      i += 1;
      continue;
    }
    const ch = pattern[i] ?? '';
    if (ch === '*') re += '[^/]*';
    else if (ch === '?') re += '[^/]';
    else re += ch.replace(/[.+^${}()|[\]\\]/g, '\\$&');
  }
  return new RegExp(`^${re}$`);
}

/** 一条 CODEOWNERS 规则是否盖住仓库里的代表性路径（含根目录文件与嵌套文件） */
export function patternCoversRepository(pattern: string): boolean {
  return PROBES.every((path) => matchCodeownersPattern(pattern, path));
}

export function matchCodeownersPattern(pattern: string, file: string): boolean {
  let source = pattern.trim();
  if (!source || source.startsWith('#')) return false;
  let directoryOnly = false;
  if (source.endsWith('/')) {
    directoryOnly = true;
    source = source.slice(0, -1);
  }
  const anchored = source.startsWith('/');
  if (anchored) source = source.slice(1);
  if (!source) return false;

  if (!anchored && !source.includes('/')) {
    const parts = file.split('/');
    const names = directoryOnly ? parts.slice(0, -1) : [parts[parts.length - 1] ?? ''];
    const re = globToRegExp(source);
    return names.some((name) => re.test(name));
  }

  if (directoryOnly) {
    return file === source || file.startsWith(`${source}/`) || globToRegExp(source).test(file);
  }
  return globToRegExp(source).test(file);
}

function stripComment(line: string): string {
  return line.replace(/\s+#.*$/, '');
}

function userLogin(token: string): string | null {
  if (!token.startsWith('@')) return null;
  const login = token.slice(1);
  if (!login || login.includes('/')) return null;
  return login;
}

/**
 * 覆盖仓库根的所有者：最后一条能匹配整个仓库的规则上的 @用户。
 * @org/team 不是个人，不发给任何人。
 */
export function codeownersRootLogins(text: string): string[] {
  let owners: string[] | null = null;
  for (const raw of text.split(/\r?\n/)) {
    const line = stripComment(raw).trim();
    if (!line || line.startsWith('#')) continue;
    const parts = line.split(/\s+/).filter(Boolean);
    const pattern = parts[0];
    if (!pattern || !patternCoversRepository(pattern)) continue;
    owners = parts.slice(1).flatMap((token) => {
      const login = userLogin(token);
      return login ? [login] : [];
    });
  }
  return owners ?? [];
}
