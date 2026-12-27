/**
 * 受管文件逻辑路径纯函数：不依赖 HarmonyOS runtime，可直接被 node 测试与原生桥复用。
 * 逻辑路径根为 `/`，映射到原生 `context.filesDir + '/aic-mobile-fs'`。
 */

export class MobileFsPathError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'MobileFsPathError';
  }
}

/** 规范化逻辑绝对路径：拒绝 NUL、反斜杠、空输入与任何 `..` 段，折叠重复 `/` 和 `.`。 */
export function normalizeLogicalPath(input: string): string {
  if (typeof input !== 'string') {
    throw new MobileFsPathError('path must be a string');
  }
  if (input.length === 0 || input.trim().length === 0) {
    throw new MobileFsPathError('path must not be empty');
  }
  if (input.indexOf('\0') !== -1) {
    throw new MobileFsPathError('path contains NUL byte');
  }
  if (input.indexOf('\\') !== -1) {
    throw new MobileFsPathError('backslash is not allowed in logical path');
  }
  const raw = input.startsWith('/') ? input : '/' + input;
  const parts = raw.split('/');
  const clean: string[] = [];
  for (const part of parts) {
    if (part.length === 0 || part === '.') {
      continue;
    }
    if (part === '..') {
      throw new MobileFsPathError('path must not contain .. segments');
    }
    clean.push(part);
  }
  return '/' + clean.join('/');
}

/** 相对路径段列表（用于逐段 lstat 检查符号链接）。 */
export function logicalSegments(logicalPath: string): string[] {
  const norm = normalizeLogicalPath(logicalPath);
  return norm === '/' ? [] : norm.substring(1).split('/');
}

/** 去掉根目录末尾多余斜杠；空根非法。 */
export function normalizeRootDir(rootDir: string): string {
  if (typeof rootDir !== 'string' || rootDir.length === 0 || rootDir.indexOf('\0') !== -1) {
    throw new MobileFsPathError('invalid native root directory');
  }
  const trimmed = rootDir.replace(/\/+$/, '');
  if (trimmed.length === 0) {
    throw new MobileFsPathError('native root directory must not be filesystem root');
  }
  return trimmed;
}

/** 逻辑路径映射到受管根内原生路径；纯映射不触碰文件系统。 */
export function resolveInRoot(rootDir: string, logicalPath: string): string {
  const root = normalizeRootDir(rootDir);
  const norm = normalizeLogicalPath(logicalPath);
  return norm === '/' ? root : root + norm;
}

export function parentLogicalPath(logicalPath: string): string {
  const norm = normalizeLogicalPath(logicalPath);
  const idx = norm.lastIndexOf('/');
  return idx <= 0 ? '/' : norm.substring(0, idx);
}

/** 目录项名必须是单层文件名，不能含路径分隔符或 NUL。 */
export function isSafeEntryName(name: string): boolean {
  return name.length > 0 && name !== '.' && name !== '..' &&
    name.indexOf('/') === -1 && name.indexOf('\\') === -1 && name.indexOf('\0') === -1;
}
