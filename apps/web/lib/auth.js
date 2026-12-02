import { getAccessToken, setAccessToken, clearAccessToken } from './api'

export function getUser() {
  // Legacy helper: access token is in memory; user should come from AuthContext.
  return null
}

export function setToken(token) {
  setAccessToken(token)
}

export function getToken() {
  return getAccessToken()
}

export function clearToken() {
  clearAccessToken()
}

export function isTokenValid() {
  return !!getAccessToken()
}
