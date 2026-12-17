import { common } from '@kit.AbilityKit'
import { fileIo as fs, fileUri } from '@kit.CoreFileKit'
import { filePreview } from '@kit.PreviewKit'
import { allowedName, discard, Document } from './FileTransfers'
import { inlineCandidate } from './Inline'

// The MIME type and suffix come from this fixed list. No URI, path, HTML,
// shortcut, package or MIME type provided by a peer is passed to Preview Kit.
export function previewMime(item: Document): string {
  if (!allowedName(item.Name) || !Number.isSafeInteger(item.Size) || item.Size <= 0 ||
    inlineCandidate(item.Name, item.Size) || item.Name.startsWith('.') || !item.Name.includes('.')) {
    return ''
  }
  switch (item.Name.substring(item.Name.lastIndexOf('.') + 1).toLowerCase()) {
    case 'txt': return 'text/plain'
    case 'pdf': return 'application/pdf'
    case 'png': return 'image/png'
    case 'jpg':
    case 'jpeg': return 'image/jpeg'
    case 'webp': return 'image/webp'
    case 'gif': return 'image/gif'
    case 'bmp': return 'image/bmp'
    case 'heic': return 'image/heic'
    case 'docx': return 'application/vnd.openxmlformats-officedocument.wordprocessingml.document'
    case 'xlsx': return 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'
    case 'pptx': return 'application/vnd.openxmlformats-officedocument.presentationml.presentation'
    default: return ''
  }
}

// Preview Kit may resolve openPreview before the external window has closed.
// Keep the disposable, session-scoped file alive until dismissal. Owner
// changes also close the window and remove the private copy.
export async function previewDocument(ctx: common.UIAbilityContext, item: Document, staging: string,
  current: () => boolean): Promise<boolean> {
  const mime = previewMime(item)
  if (!mime || !current() || !staging.startsWith(ctx.filesDir + '/node/file-transfer/') ||
    !/^[a-zA-Z0-9_-]{1,80}\/save-[0-9a-f]{32}$/.test(staging.substring((ctx.filesDir + '/node/file-transfer/').length)) ||
    !canIUse('SystemCapability.FileManagement.FilePreview.Core')) {
    return false
  }
  const path = staging + item.Name.substring(item.Name.lastIndexOf('.')).toLowerCase()
  let opened = false
  let renamed = false
  try {
    const stat = await fs.lstat(staging)
    if (!stat.isFile() || stat.size !== item.Size || !current() || await filePreview.hasDisplayed(ctx)) {
      return false
    }
    await fs.rename(staging, path)
    renamed = true
    const uri = fileUri.getUriFromPath(path)
    if (!await filePreview.canPreview(ctx, uri) || !current()) {
      return false
    }
    await filePreview.openPreview(ctx, { title: item.Name, uri: uri, mimeType: mime })
    opened = true
    let displayed = false
    const started = Date.now()
    while (current()) {
      if (await filePreview.hasDisplayed(ctx)) {
        displayed = true
      } else if (displayed || Date.now() - started >= 3000) {
        opened = false
        return displayed
      }
      await new Promise<void>((resolve) => setTimeout(resolve, 500))
    }
    return displayed
  } catch (e) {
    return false
  } finally {
    if (opened) {
      try {
        await filePreview.closePreview(ctx)
      } catch (e) {}
    }
    if (renamed) {
      await discard(path)
    }
  }
}
