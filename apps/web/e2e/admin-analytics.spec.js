const { test, expect } = require('@playwright/test')

const adminEmail = process.env.E2E_ADMIN_EMAIL || 'e2e_14dadd67@example.com'
const adminPassword = process.env.E2E_ADMIN_PASSWORD || 'Password123!'

test.describe('admin analytics flow', () => {
  test('login redirects to the admin dashboard and renders live analytics', async ({ page }) => {
    const overviewResponse = page.waitForResponse(
      (response) =>
        response.url().includes('/api/v1/analytics/overview') &&
        response.request().method() === 'GET',
      { timeout: 60_000 }
    )

    await page.goto('/guest/login')
    await expect(page.getByPlaceholder('nama@email.com')).toBeVisible()

    await page.getByPlaceholder('nama@email.com').fill(adminEmail)
    await page.locator('input[type="password"]').fill(adminPassword)
    await page.locator('button[type="submit"]').click()

    // /dashboard is a role router; an ADMIN must land on /admin/dashboard.
    await expect(page).toHaveURL(/\/admin\/dashboard$/, { timeout: 45_000 })
    await expect(page.getByRole('heading', { name: 'Panel Admin' })).toBeVisible()

    await page.getByRole('button', { name: /Analytics/ }).click()
    await expect(page.getByText('Analytics (Data Aktual)')).toBeVisible()

    const overview = await overviewResponse
    expect(overview.status()).toBe(200)
    const payload = await overview.json()
    const data = payload.data ?? payload
    expect(data).toBeTruthy()

    // The dashboard must show real values, not the error fallback.
    await expect(page.getByText('Pengguna Baru')).toBeVisible()
    await expect(page.getByText('Data analytics belum tersedia.')).toHaveCount(0)
    await expect(page.getByText('Diskusi Baru')).toBeVisible()
  })
})
