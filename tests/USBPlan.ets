// Only appended to a temporary USB verification build. The production
// config() implementation and AppPolicyPanel are exercised unchanged.
function usbPlan(plan: Plan, selected: boolean, lab: boolean, policy: AppPolicy): vpnExtension.VpnConfig {
  if (!DEBUG || !lab || selected || plan.Exit) {
    throw new Error('USB scope mismatch')
  }
  if (policy.Mode === 'all') {
    // Keep the usual USB allowlist for the DNS and subnet tests.
    return config(plan, false, true, policy)
  }
  // Testing blockedApplications needs an actual system denylist. Limit
  // BOTH cases to one isolated documentation IP per family. Do not set
  // VPN DNS, search domains, CGNAT ranges, LAN or any default route.
  if (!['include', 'exclude'].includes(policy.Mode) || policy.Bundles.length !== 1 ||
    policy.Bundles[0] !== 'com.huawei.hmos.browser' || plan.Nameservers?.length ||
    !plan.Subnets?.includes('198.51.100.0/24') || !plan.Subnets?.includes('2001:db8:44::/64')) {
    throw new Error('USB scoped policy requires both approved test prefixes and no VPN DNS')
  }
  const limited: Plan = { Addresses: plan.Addresses, Routes: ['198.51.100.42/32', '2001:db8:44::42/128'] }
  return config(limited, false, false, policy)
}
