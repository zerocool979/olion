import axios from 'axios'

const baseURL =
  process.env.NEXT_PUBLIC_API_URL ||
  process.env.NEXT_PUBLIC_API_BASE_URL ||
  'http://localhost:8080/api/v1'

let accessToken = null
let refreshPromise = null

export function getAccessToken() {
  return accessToken
}

export function setAccessToken(token) {
  accessToken = token || null
}

export function clearAccessToken() {
  accessToken = null
}

const api = axios.create({
  baseURL,
  withCredentials: true,
  headers: {
    'Content-Type': 'application/json',
  },
})

function isEnvelope(payload) {
  return payload && typeof payload === 'object' && 'data' in payload && ('meta' in payload || 'error' in payload)
}

api.interceptors.request.use((config) => {
  if (accessToken) {
    config.headers = config.headers || {}
    config.headers.Authorization = `Bearer ${accessToken}`
  }
  return config
})

async function refreshAccessToken() {
  if (!refreshPromise) {
    refreshPromise = api
      .post('/auth/refresh', {}, { skipAuthRefresh: true })
      .then((res) => {
        const data = res.data?.data || res.data
        const token = data?.access_token || data?.token || null
        setAccessToken(token)
        return token
      })
      .finally(() => {
        refreshPromise = null
      })
  }
  return refreshPromise
}

api.interceptors.response.use(
  (response) => {
    const payload = response.data
    if (isEnvelope(payload) && payload.data !== undefined) {
      response.meta = payload.meta
      response.data = payload.data
    }
    return response
  },
  async (error) => {
    const original = error.config || {}
    const status = error.response?.status
    const payload = error.response?.data
    if (isEnvelope(payload) && payload.error) {
      error.response.data = payload.error
      error.response.meta = payload.meta
    }

    const isAuthRoute = typeof original.url === 'string' && original.url.includes('/auth/')
    if (status === 401 && !original._retry && !original.skipAuthRefresh && !isAuthRoute) {
      original._retry = true
      try {
        const token = await refreshAccessToken()
        if (token) {
          original.headers = original.headers || {}
          original.headers.Authorization = `Bearer ${token}`
          return api(original)
        }
      } catch (_) {
        clearAccessToken()
      }
    }

    if (status === 401 && typeof window !== 'undefined') {
      const currentPath = window.location.pathname
      if (!currentPath.startsWith('/guest/')) {
        clearAccessToken()
      }
    }
    return Promise.reject(error)
  }
)

export { refreshAccessToken }
export default api
