const { test, expect } = require('@playwright/test')

test.describe('public categories', () => {
  test('renders the seeded category list from the gateway', async ({ page }) => {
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
    await expect(page.getByText('Semua Kategori')).toBeVisible()

    const response = await categoriesResponse
    expect(response.status()).toBe(200)

    // db/operational/seed/000001_categories.sql seeds six core categories.
    // The page must actually render them (the legacy code double-unwrapped the
    // axios envelope and silently rendered an empty grid).
    const cards = page.locator('.category-card')
    await expect(cards.first()).toBeVisible()
    expect(await cards.count()).toBeGreaterThan(0)

    await expect(page.locator('.error-banner')).toHaveCount(0)
  })
})
