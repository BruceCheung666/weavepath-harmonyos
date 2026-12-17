import { connection, http, socket } from '@kit.NetworkKit'
import { BusinessError, deviceInfo } from '@kit.BasicServicesKit'
import probe from 'librouteprobe.so'

interface RouteQuery {
  Address: string
  Routes: string[]
}

// Only test an explicitly entered origin. Never store the hostname or send
// credentials, query parameters, cookies, or requests to redirect targets.
export function serviceHost(value: string): string {
  const name = value.trim().toLowerCase().replace(/^https:\/\//, '').replace(/\/$/, '')
  if (!name || name.length > 253 || /^[0-9.]+$/.test(name)) {
    return ''
  }
  for (const label of name.split('.')) {
    if (!/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(label)) {
      return ''
    }
  }
  return name
}

function routeIndex(ip: string, subnets: string[]): number {
  const query: RouteQuery = { Address: ip, Routes: subnets }
  return probe.routeIndex(JSON.stringify(query))
}

function describe(ip: string, subnets: string[]): string {
  const index = routeIndex(ip, subnets)
  if (index < 0) {
    return '无法确定路由'
  }
  return index ? '匹配 ' + subnets[index - 1] : '未匹配子网路由'
}

export function supportsHTTPSCheck(): boolean {
  // Only new SDKs can explicitly disable redirect following.
  return deviceInfo.sdkApiVersion >= 23
}

async function checkTCP(ip: string, port: number, subnets: string[]): Promise<string> {
  const tcp = socket.constructTCPSocketInstance()
  try {
    await tcp.connect({ address: { address: ip, family: ip.includes(':') ? 2 : 1, port: port }, timeout: 7500 })
    return 'TCP ' + port + ' 已连接 · ' + describe(ip, subnets)
  } catch (e) {
    return 'TCP ' + port + ' 连接失败 ' + (e as BusinessError).code
  } finally {
    try {
      await tcp.close()
    } catch (ignored) {}
  }
}

export async function checkService(value: string, subnets: string[]): Promise<string> {
  // Literal endpoints are eligible only on one of the attached subnet routes.
  // Go's netip validates the address and does the actual prefix comparison.
  const endpoint = value.trim().match(/^(?:([0-9.]+)|\[([a-fA-F0-9:]+)\]):([0-9]{1,5})$/)
  if (endpoint) {
    const ip = endpoint[1] || endpoint[2]
    const port = Number(endpoint[3])
    if (port < 1 || port > 65535 || routeIndex(ip, subnets) <= 0) {
      return '请检查端口及地址是否属于已应用的子网'
    }
    return checkTCP(ip, port, subnets)
  }
  const host = serviceHost(value)
  if (!host) {
    return '请输入域名或子网 IP 和端口，如 192.0.2.1:443'
  }
  let addresses: connection.NetAddress[]
  try {
    addresses = await connection.getAddressesByName(host)
    if (!addresses.length) {
      return '系统 DNS 没有返回地址'
    }
  } catch (e) {
    return '系统 DNS 解析失败'
  }
  const dns = '系统 DNS · ' + addresses.map((a: connection.NetAddress) => describe(a.address, subnets)).join('，')
  if (deviceInfo.sdkApiVersion < 23) {
    return dns + '\n' + await checkTCP(addresses[0].address, 443, subnets)
  }
  const request = http.createHttp()
  try {
    const options: http.HttpRequestOptions = {
      method: http.RequestMethod.HEAD, usingCache: false, usingProxy: false,
      connectTimeout: 7500, readTimeout: 7500
    }
    if (deviceInfo.sdkApiVersion >= 23) {
      options.maxRedirects = 0
    }
    const response = await request.request('https://' + host + '/', options)
    let route = '未获取连接地址'
    if (deviceInfo.sdkApiVersion >= 24) {
      const detail = response.connectionExtraInfo
      if (detail && !detail.isProxyConnection && !detail.isCacheHit && detail.remoteAddress) {
        route = describe(detail.remoteAddress, subnets)
      }
    }
    return dns + '\nHTTPS ' + response.responseCode + ' · ' + route
  } catch (e) {
    const code = (e as BusinessError).code
    return dns + (code === 2300047 ? '\nHTTPS 返回重定向，未跟随' : '\nHTTPS 请求失败 ' + code)
  } finally {
    request.destroy()
  }
}
