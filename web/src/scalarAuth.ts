// Scalar keeps entered credentials in localStorage (persistAuth), one entry per
// document, and never expires them. These two keep that to the token's lifetime.

const PREFIX = 'scalar-reference-auth-' // @scalar/helpers REFERENCE_LS_KEYS.AUTH + '-' + slug
const JWT = /^[\w-]+\.([\w-]+)\.[\w-]*$/

/** True for a JWT whose `exp` has passed. Opaque tokens and JWTs without `exp` are kept. */
export function isExpiredJwt(value: string, now = Date.now()): boolean {
  const payload = JWT.exec(value.replace(/^Bearer\s+/i, ''))?.[1]
  if (!payload) return false
  try {
    const { exp } = JSON.parse(atob(payload.replace(/-/g, '+').replace(/_/g, '/')))
    return typeof exp === 'number' && exp * 1000 <= now
  } catch {
    return false
  }
}

// Blanks expired JWTs in place, so the structure Scalar wrote (and the other schemes of
// the document, e.g. an API key) stays as it is.
function blankExpired(v: unknown): boolean {
  let changed = false
  if (Array.isArray(v) || (v && typeof v === 'object')) {
    const o = v as Record<string, unknown>
    for (const k of Object.keys(o)) {
      if (typeof o[k] === 'string' && isExpiredJwt(o[k])) {
        o[k] = ''
        changed = true
      } else if (blankExpired(o[k])) {
        changed = true
      }
    }
  }
  return changed
}

function authKeys(): string[] {
  return Object.keys(localStorage).filter((k) => k.startsWith(PREFIX))
}

/** Run before Scalar loads the stored credentials. */
export function purgeExpiredAuth() {
  try {
    for (const key of authKeys()) {
      const value = JSON.parse(localStorage.getItem(key) ?? 'null')
      if (blankExpired(value)) localStorage.setItem(key, JSON.stringify(value))
    }
  } catch { /* storage blocked or not ours: Scalar copes */ }
}

/** Sign-out: forget every credential entered in the docs. */
export function clearAuth() {
  try {
    for (const key of authKeys()) localStorage.removeItem(key)
  } catch { /* storage blocked */ }
}
