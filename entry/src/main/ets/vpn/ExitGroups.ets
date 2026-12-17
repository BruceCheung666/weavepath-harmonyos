import type { Peer } from './Client'

export interface ExitCountry {
  Code: string
  Name: string
  Cities: Peer[]
  Best: string
}

// Follow Android's selection order. Retain the current choice even if it
// went offline. Only suggest an online, unexpired node for a new choice.
export function countries(nodes: Peer[], selected: string): ExitCountry[] {
  const byCountry = new Map<string, Peer[]>()
  for (let node of nodes) {
    if (!node.Mullvad || !node.ExitID || ((!node.Online || node.Expired) && node.ExitID !== selected)) {
      continue
    }
    const key = node.CountryCode || node.Country || '其他'
    let candidates = byCountry.get(key)
    if (!candidates) {
      candidates = []
      byCountry.set(key, candidates)
    }
    candidates.push(node)
  }
  const result: ExitCountry[] = []
  byCountry.forEach((nodes: Peer[], code: string) => {
    const cities = new Map<string, Peer>()
    let best = ''
    nodes.sort((a: Peer, b: Peer) => (b.Priority || 0) - (a.Priority || 0) || a.Name.localeCompare(b.Name))
    for (let node of nodes) {
      if (!best && node.Online && !node.Expired) {
        best = node.ExitID || ''
      }
      const city = node.City || node.Name
      if (!cities.has(city) || node.ExitID === selected) {
        cities.set(city, node)
      }
    }
    const list: Peer[] = []
    cities.forEach((peer: Peer) => { list.push(peer) })
    list.sort((a: Peer, b: Peer) => (a.City || a.Name).localeCompare(b.City || b.Name))
    result.push({ Code: code, Name: nodes[0].Country || code, Cities: list, Best: best })
  })
  return result.sort((a: ExitCountry, b: ExitCountry) => a.Name.localeCompare(b.Name))
}
