import { common } from '@kit.AbilityKit';
import { BusinessError } from '@kit.BasicServicesKit';
import { util } from '@kit.ArkTS';
import { fileIo } from '@kit.CoreFileKit';
import {
  MobileFsPathError,
  isSafeEntryName,
  logicalSegments,
  normalizeLogicalPath,
  normalizeRootDir,
  parentLogicalPath,
  resolveInRoot
} from '../shared/MobileFsPath';
import { MobileHostError } from './MobileHostProtocol';

const MAX_READ_BYTES: number = 256 * 1024;
const DEFAULT_READ_BYTES: number = 256 * 1024;

function isBusinessError(error: Object): boolean {
  return (error as BusinessError).code !== undefined && typeof (error as BusinessError).code === 'number';
}

function isNotFoundError(error: Object): boolean {
  return isBusinessError(error) && Number((error as BusinessError).code) === 13900002;
}

/** fs 错误码统一映射为桥契约稳定 code，绝不回传原生绝对路径。 */
export function mapFsError(error: Object, fallbackMessage: string): MobileHostError {
  if (error instanceof MobileHostError) {
    return error;
  }
  if (error instanceof MobileFsPathError) {
    return new MobileHostError('invalid_argument', error.message);
  }
  const rawMessage = error instanceof Error ? error.message : String(error);
  if (isBusinessError(error)) {
    const code = Number((error as BusinessError).code);
    if (code === 13900002) {
      return new MobileHostError('not_found', 'Path does not exist');
    }
    if (code === 13900012 || code === 13900001 || code === 201) {
      return new MobileHostError('permission_denied', 'Permission denied for managed file operation');
    }
    if (code === 13900020 || code === 13900015 || code === 13900018) {
      return new MobileHostError('invalid_argument', rawMessage);
    }
  }
  return new MobileHostError('internal', rawMessage.length > 0 ? rawMessage : fallbackMessage);
}

export class MobileFsBridge {
  private readonly rootDir: string;

  constructor(context: common.UIAbilityContext) {
    this.rootDir = normalizeRootDir(context.filesDir + '/aic-mobile-fs');
  }

  private mkdirs(target: string): void {
    try {
      fileIo.mkdirSync(target, true);
    } catch (error) {
      try {
        const st = fileIo.lstatSync(target);
        if (st.isDirectory()) {
          return;
        }
      } catch (_) {
      }
      throw mapFsError(error as Object, 'Failed to create directory');
    }
  }

  ensureRoot(): void {
    try {
      if (!fileIo.accessSync(this.rootDir)) {
        this.mkdirs(this.rootDir);
      }
    } catch (error) {
      throw mapFsError(error as Object, 'Failed to create managed root directory');
    }
  }

  /**
   * 解析逻辑路径并逐段 lstat：鸿蒙 fs 未暴露 realpath，因此任何已存在的路径段
   * 若为符号链接一律拒绝（NOFOLLOW 语义），保证路径永远不可能经 symlink 逃出根目录。
   */
  private targetPath(logicalPath: string): string {
    this.ensureRoot();
    try {
      const segments = logicalSegments(logicalPath);
      let current = this.rootDir;
      for (const segment of segments) {
        current = current + '/' + segment;
        let st: fileIo.Stat | null = null;
        try {
          st = fileIo.lstatSync(current);
        } catch (error) {
          if (isNotFoundError(error as Object)) {
            break;
          }
          throw mapFsError(error as Object, 'Failed to inspect path');
        }
        if (st.isSymbolicLink()) {
          throw new MobileHostError('permission_denied', 'Symbolic links are not allowed in managed paths');
        }
      }
      return resolveInRoot(this.rootDir, logicalPath);
    } catch (error) {
      throw mapFsError(error as Object, 'Invalid managed path');
    }
  }

  private requireNonRoot(logicalPath: string): void {
    if (normalizeLogicalPath(logicalPath) === '/') {
      throw new MobileHostError('invalid_argument', 'Operation is not allowed on managed root /');
    }
  }

  async invoke(method: string, params: Record<string, Object>): Promise<Record<string, Object>> {
    try {
      switch (method) {
        case 'fs_stat':
          return this.statPath(String(params['path'] ?? ''));
        case 'fs_read':
          return await this.readFile(params);
        case 'fs_write':
          return await this.writeFile(params);
        case 'fs_list':
          return this.listDir(String(params['path'] ?? ''));
        case 'fs_mkdir': {
          const target = this.targetPath(String(params['path'] ?? ''));
          this.mkdirs(target);
          return { 'ok': true };
        }
        case 'fs_remove':
          return this.removePath(params);
        case 'fs_move':
          return this.movePath(params);
        default:
          throw new MobileHostError('unsupported', `Unsupported fs method: ${method}`);
      }
    } catch (error) {
      throw mapFsError(error as Object, `fs method ${method} failed`);
    }
  }

  private statPath(rawPath: string): Record<string, Object> {
    const logical = normalizeLogicalPath(rawPath);
    const target = this.targetPath(logical);
    let st: fileIo.Stat;
    try {
      st = fileIo.lstatSync(target);
    } catch (error) {
      if (isNotFoundError(error as Object)) {
        return { 'kind': 'none' };
      }
      throw mapFsError(error as Object, 'Failed to stat path');
    }
    if (st.isSymbolicLink()) {
      return { 'kind': 'none' };
    }
    const mtimeMs = Math.round(st.mtime * 1000);
    if (st.isDirectory()) {
      return { 'kind': 'directory', 'size': st.size, 'mtimeMs': mtimeMs };
    }
    if (st.isFile()) {
      return { 'kind': 'file', 'size': st.size, 'mtimeMs': mtimeMs };
    }
    return { 'kind': 'none' };
  }

  private async readFile(params: Record<string, Object>): Promise<Record<string, Object>> {
    const target = this.targetPath(String(params['path'] ?? ''));
    let st: fileIo.Stat;
    try {
      st = fileIo.lstatSync(target);
    } catch (error) {
      if (isNotFoundError(error as Object)) {
        throw new MobileHostError('not_found', 'File does not exist');
      }
      throw mapFsError(error as Object, 'Failed to inspect file');
    }
    if (st.isDirectory() || !st.isFile()) {
      throw new MobileHostError('invalid_argument', 'Target is not a regular file');
    }
    const offset = params['offset'] === undefined ? 0 : Number(params['offset']);
    if (!Number.isFinite(offset) || offset < 0 || Math.floor(offset) !== offset) {
      throw new MobileHostError('invalid_argument', 'offset must be a non-negative integer');
    }
    let length = params['length'] === undefined ? DEFAULT_READ_BYTES : Number(params['length']);
    if (!Number.isFinite(length) || length < 0 || Math.floor(length) !== length) {
      throw new MobileHostError('invalid_argument', 'length must be a non-negative integer');
    }
    length = Math.min(length, MAX_READ_BYTES);

    const size = st.size;
    const mtimeMs = Math.round(st.mtime * 1000);
    if (offset >= size || length === 0) {
      return { 'dataBase64': '', 'size': size, 'mtimeMs': mtimeMs };
    }
    const toRead = Math.min(length, size - offset);
    const buffer = new ArrayBuffer(toRead);
    let readTotal = 0;
    const file = await fileIo.open(target, fileIo.OpenMode.READ_ONLY);
    try {
      while (readTotal < toRead) {
        const chunk = new ArrayBuffer(toRead - readTotal);
        const n = await fileIo.read(file.fd, chunk, { offset: offset + readTotal, length: toRead - readTotal });
        if (n <= 0) {
          break;
        }
        const view = new Uint8Array(chunk);
        const dst = new Uint8Array(buffer);
        for (let i = 0; i < n; i++) {
          dst[readTotal + i] = view[i];
        }
        readTotal += n;
      }
    } finally {
      await fileIo.close(file);
    }
    const data = new Uint8Array(buffer, 0, readTotal);
    const base64 = new util.Base64Helper().encodeToStringSync(data);
    return { 'dataBase64': base64, 'size': size, 'mtimeMs': mtimeMs };
  }

  private async writeFile(params: Record<string, Object>): Promise<Record<string, Object>> {
    const logical = normalizeLogicalPath(String(params['path'] ?? ''));
    this.requireNonRoot(logical);
    if (params['dataBase64'] === undefined || typeof params['dataBase64'] !== 'string') {
      throw new MobileHostError('invalid_argument', 'dataBase64 is required');
    }
    const append = params['append'] === true;
    let bytes: Uint8Array;
    try {
      bytes = new util.Base64Helper().decodeSync(String(params['dataBase64']));
    } catch (_) {
      throw new MobileHostError('invalid_argument', 'dataBase64 is not valid base64');
    }
    const buffer = bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength) as ArrayBuffer;
    const target = this.targetPath(logical);

    try {
      const parent = resolveInRoot(this.rootDir, parentLogicalPath(logical));
      this.mkdirs(parent);
      if (append) {
        const file = await fileIo.open(target,
          fileIo.OpenMode.WRITE_ONLY | fileIo.OpenMode.CREATE | fileIo.OpenMode.APPEND);
        try {
          if (bytes.byteLength > 0) {
            let written = 0;
            while (written < bytes.byteLength) {
              written += await fileIo.write(file.fd, buffer, { offset: written, length: bytes.byteLength - written });
            }
          }
        } finally {
          await fileIo.close(file);
        }
      } else {
        // 临时文件 + rename 原子替换，避免读端看到半写状态。
        const tmp = target + `.aic-tmp-${Date.now()}-${Math.floor(Math.random() * 1000000)}`;
        try {
          const file = await fileIo.open(tmp,
            fileIo.OpenMode.WRITE_ONLY | fileIo.OpenMode.CREATE | fileIo.OpenMode.TRUNC);
          try {
            let written = 0;
            while (written < bytes.byteLength) {
              written += await fileIo.write(file.fd, buffer, { offset: written, length: bytes.byteLength - written });
            }
          } finally {
            await fileIo.close(file);
          }
          fileIo.renameSync(tmp, target);
        } catch (error) {
          try {
            if (fileIo.accessSync(tmp)) {
              fileIo.unlinkSync(tmp);
            }
          } catch (_) {
          }
          throw mapFsError(error as Object, 'Failed to write file');
        }
      }
      const st = fileIo.lstatSync(target);
      return { 'size': st.size, 'mtimeMs': Math.round(st.mtime * 1000) };
    } catch (error) {
      throw mapFsError(error as Object, 'Failed to write managed file');
    }
  }

  private listDir(rawPath: string): Record<string, Object> {
    const target = this.targetPath(rawPath);
    let st: fileIo.Stat;
    try {
      st = fileIo.lstatSync(target);
    } catch (error) {
      if (isNotFoundError(error as Object)) {
        throw new MobileHostError('not_found', 'Directory does not exist');
      }
      throw mapFsError(error as Object, 'Failed to inspect directory');
    }
    if (!st.isDirectory()) {
      throw new MobileHostError('invalid_argument', 'Target is not a directory');
    }
    const names = fileIo.listFileSync(target, { recursion: false });
    names.sort((a: string, b: string): number => a < b ? -1 : (a > b ? 1 : 0));
    const entries: Record<string, Object>[] = [];
    for (const name of names) {
      if (!isSafeEntryName(name)) {
        continue;
      }
      try {
        const childSt = fileIo.lstatSync(target + '/' + name);
        const mtimeMs = Math.round(childSt.mtime * 1000);
        if (childSt.isSymbolicLink()) {
          entries.push({ 'name': name, 'kind': 'symlink', 'size': childSt.size, 'mtimeMs': mtimeMs });
        } else if (childSt.isDirectory()) {
          entries.push({ 'name': name, 'kind': 'directory', 'size': childSt.size, 'mtimeMs': mtimeMs });
        } else {
          entries.push({ 'name': name, 'kind': 'file', 'size': childSt.size, 'mtimeMs': mtimeMs });
        }
      } catch (_) {
        // 列出过程中被并发删除的条目跳过即可。
      }
    }
    return { 'entries': entries as Object };
  }

  private removePath(params: Record<string, Object>): Record<string, Object> {
    const logical = normalizeLogicalPath(String(params['path'] ?? ''));
    this.requireNonRoot(logical);
    const target = this.targetPath(logical);
    const recursive = params['recursive'] === true;
    let st: fileIo.Stat;
    try {
      st = fileIo.lstatSync(target);
    } catch (error) {
      if (isNotFoundError(error as Object)) {
        throw new MobileHostError('not_found', 'Path does not exist');
      }
      throw mapFsError(error as Object, 'Failed to inspect path');
    }
    if (st.isDirectory()) {
      if (!recursive) {
        const children = fileIo.listFileSync(target, { recursion: false });
        if (children.length > 0) {
          throw new MobileHostError('invalid_argument', 'Directory is not empty (pass recursive:true)');
        }
      }
      this.removeRecursive(target);
    } else {
      fileIo.unlinkSync(target);
    }
    return { 'ok': true };
  }

  private removeRecursive(target: string): void {
    const st = fileIo.lstatSync(target);
    if (st.isDirectory() && !st.isSymbolicLink()) {
      const children = fileIo.listFileSync(target, { recursion: false });
      for (const name of children) {
        if (isSafeEntryName(name)) {
          this.removeRecursive(target + '/' + name);
        }
      }
      fileIo.rmdirSync(target);
    } else {
      fileIo.unlinkSync(target);
    }
  }

  private movePath(params: Record<string, Object>): Record<string, Object> {
    const srcLogical = normalizeLogicalPath(String(params['src'] ?? ''));
    const dstLogical = normalizeLogicalPath(String(params['dst'] ?? ''));
    this.requireNonRoot(srcLogical);
    this.requireNonRoot(dstLogical);
    const src = this.targetPath(srcLogical);
    const dst = this.targetPath(dstLogical);
    if (!fileIo.accessSync(src)) {
      throw new MobileHostError('not_found', 'Source path does not exist');
    }
    // 契约约定目标父目录由 JS 先 fs_mkdir，此处不隐式建父目录。
    const dstParent = resolveInRoot(this.rootDir, parentLogicalPath(dstLogical));
    if (!fileIo.accessSync(dstParent)) {
      throw new MobileHostError('not_found', 'Destination parent directory does not exist (use fs_mkdir first)');
    }
    fileIo.renameSync(src, dst);
    return { 'ok': true };
  }
}
