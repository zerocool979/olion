import { createContext, useState, useEffect, useCallback } from 'react'
import api, { setAccessToken, clearAccessToken, refreshAccessToken } from '../lib/api'

export const AuthContext = createContext()

export function AuthProvider({ children }) {
  const [token, setTokenState] = useState(null)
  const [user, setUser] = useState(null)
  const [loading, setLoading] = useState(true)

  const applySession = useCallback((nextToken, nextUser) => {
    setAccessToken(nextToken)
    setTokenState(nextToken || null)
    setUser(nextUser || null)
  }, [])

  const hydrateUser = useCallback(async () => {
    try {
      const me = await api.get('/users/me', { skipAuthRefresh: true })
      const payload = me.data?.user ? me.data : { user: me.data }
      setUser(payload.user || null)
      return payload.user || null
    } catch {
      clearAccessToken()
      setTokenState(null)
      setUser(null)
      return null
    }
  }, [])

  useEffect(() => {
    let mounted = true
    ;(async () => {
      try {
        const refreshed = await refreshAccessToken()
        if (!mounted) return
        if (refreshed) {
          setTokenState(refreshed)
          await hydrateUser()
        } else {
          clearAccessToken()
          setTokenState(null)
          setUser(null)
        }
      } catch {
        if (!mounted) return
        clearAccessToken()
        setTokenState(null)
        setUser(null)
      } finally {
        if (mounted) setLoading(false)
      }
    })()
    return () => {
      mounted = false
    }
  }, [hydrateUser])

  const login = useCallback((newToken, userData) => {
    applySession(newToken, userData || null)
  }, [applySession])

  const logout = useCallback(async () => {
    try {
      await api.post('/auth/logout', {})
    } catch {}
    clearAccessToken()
    setTokenState(null)
    setUser(null)
  }, [])

  const updateUser = useCallback((updater) => {
    setUser((prev) => {
      if (!prev) return prev
      return typeof updater === 'function' ? updater(prev) : { ...prev, ...updater }
    })
  }, [])

  const refreshUser = useCallback(async () => {
    try {
      const res = await api.get('/users/me')
      const payload = res.data?.user ? res.data : { user: res.data }
      setUser(payload.user || null)
      return payload.user || null
    } catch {
      return null
    }
  }, [])

  return (
    <AuthContext.Provider value={{ token, user, login, logout, loading, updateUser, refreshUser }}>
      {children}
    </AuthContext.Provider>
  )
}
