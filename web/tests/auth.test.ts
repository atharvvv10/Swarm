import { describe, expect, it } from 'vitest'
import { clearOperatorToken, loadOperatorToken, operatorHeaders, saveOperatorToken } from '../src/lib/auth'

describe('operator auth helper', () => {
  it('omits the bearer header when no token is supplied', () => {
    expect(operatorHeaders()).toEqual({})
    expect(operatorHeaders('')).toEqual({})
  })

  it('adds a standard bearer header when a token is supplied', () => {
    expect(operatorHeaders('secret-token')).toEqual({ Authorization: 'Bearer secret-token' })
  })

  it('keeps the operator token in session storage', () => {
    clearOperatorToken()
    expect(loadOperatorToken()).toBe('')
    saveOperatorToken('session-only-token')
    expect(loadOperatorToken()).toBe('session-only-token')
    clearOperatorToken()
    expect(loadOperatorToken()).toBe('')
  })
})
