const { test, expect } = require('@playwright/test')

/**
 * Production smoke test.
 *
 * Disabled by default so it never runs against the ephemeral CI stack. Run it
 * explicitly against a deployed environment:
 *
 *   E2E_TARGET=production E2E_BASE_URL=https://olion.example.com \
 *     npx playwright test e2e/production-smoke.spec.js
 */
test.describe('production smoke', () => {
  test.skip(
    process.env.E2E_TARGET !== 'production',
    'set E2E_TARGET=production and E2E_BASE_URL to run the production smoke test'
  )

  test('landing, login and categories render against the deployed stack', async ({ page }) => {
    const home = await page.goto('/')
    expect(home?.status() ?? 200).toBeLessThan(400)
    await expect(page.locator('body')).toBeVisible()

    await page.goto('/guest/login')
    await expect(page.getByRole('heading', { name: 'Masuk ke akun' })).toBeVisible()
    await expect(page.getByPlaceholder('nama@email.com')).toBeVisible()

    const categoriesResponse = page.waitForResponse(
      (response) =>
        response.url().includes('/api/v1/categories') &&
        response.request().method() === 'GET',
      { timeout: 30_000 }
    )
    await page.goto('/categories')
    await expect(
      page.getByRole('heading', { name: 'Kategori', exact: true })
    ).toBeVisible()

    const response = await categoriesResponse
    expect(response.status()).toBe(200)
  })
})
