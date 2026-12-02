const OPERATOR_TOKEN_KEY = 'swarm.operator.token.v1'

/** Bearer headers for privileged host REST calls when auth is configured. */
export function operatorHeaders(token?: string): Record<string, string> {
  return token ? { Authorization: `Bearer ${token}` } : {}
}

export function loadOperatorToken(): string {
  try {
    return sessionStorage.getItem(OPERATOR_TOKEN_KEY) ?? ''
  } catch {
    return ''
  }
}

export function saveOperatorToken(token: string): void {
  try {
    sessionStorage.setItem(OPERATOR_TOKEN_KEY, token)
  } catch {
    // Session storage may be unavailable in privacy modes; the token still
    // works for the current page session.
  }
}

export function clearOperatorToken(): void {
  try {
    sessionStorage.removeItem(OPERATOR_TOKEN_KEY)
  } catch {
    // Nothing to clear when storage is unavailable.
  }
}
