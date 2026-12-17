import { pasteboard } from '@kit.BasicServicesKit'

// Addresses and public keys should not leave this device via Harmony's
// distributed clipboard. We never request read access to the clipboard.
export async function writeLocal(value: string): Promise<boolean> {
  try {
    const data = pasteboard.createData(pasteboard.MIMETYPE_TEXT_PLAIN, value)
    const property = data.getProperty()
    property.shareOption = pasteboard.ShareOption.LOCALDEVICE
    data.setProperty(property)
    await pasteboard.getSystemPasteboard().setData(data)
    return true
  } catch (e) {
    return false
  }
}

export function copyFeedback(written: boolean): string {
  return written ? '已复制到本机' : '无法复制，请重试'
}

export async function copyLocal(value: string): Promise<string> {
  return copyFeedback(await writeLocal(value))
}
