const { test, expect } = require('@playwright/test');

test('动作预览仅说明下一步，不访问来源、体检或写剪贴板', async ({ page }) => {
  let requests = 0;
  await page.route('**/conf/config.js', route => route.fulfill({
    contentType: 'application/javascript', body: 'window.config={apiUrl:"https://api.example.test",managedLinksEnabled:true}',
  }));
  await page.addInitScript(() => {
    window.copyCount = 0;
    Object.defineProperty(navigator, 'clipboard', { value: { writeText: async () => { window.copyCount++; } } });
  });
  await page.goto('/');
  await page.route(/example\.test|\/(managed|short)-api\/|\/sub\?/, route => { requests++; return route.abort(); });
  const urlsInput = page.getByLabel('订阅链接', { exact: true });
  await urlsInput.fill('https://source.example.test/sub?token=private-test-only');
  await urlsInput.blur();
  const token = page.locator('[data-edit="config"]');
  await token.hover();
  const tip = page.getByRole('tooltip');
  await expect(tip).toHaveText('选择预设规则，或填入自己的规则地址。');
  await expect(token).toHaveAccessibleDescription('选择预设规则，或填入自己的规则地址。');
  await tip.hover();
  await expect(tip).toBeVisible();
  await page.mouse.move(1, 1);
  await expect(tip).toHaveCount(0);
  const key = page.locator('.primary-action-button');
  await key.hover();
  await expect(tip).toContainText('在本地生成并复制');
  const b = await tip.boundingBox();
  expect(b.x).toBeGreaterThanOrEqual(0);
  expect(b.x + b.width).toBeLessThanOrEqual(page.viewportSize().width);
  await expect(page.locator('#editor')).toHaveCount(0);
  const summary = page.getByText('托管订阅链接', { exact: true });
  await summary.scrollIntoViewIfNeeded();
  await page.mouse.move(1, 1);
  await summary.hover();
  await expect(tip).toContainText('发布、轮换和撤销');
  await expect(summary.locator('..')).not.toHaveAttribute('open', '');
  expect(requests).toBe(0);
  expect(await page.evaluate(() => window.copyCount)).toBe(0);
  await key.click();
  expect(await page.evaluate(() => window.copyCount)).toBe(1);
  await page.getByRole('button', { name: '检查订阅' }).hover();
  await expect(tip).toHaveText('请求后端检查来源和转换结果。');
  expect(requests).toBe(0);
});

test('Tab 可读提示，Esc 可关闭，减少动效时按下主按钮不位移', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.goto('/');
  await page.keyboard.press('Tab');
  await page.keyboard.press('Tab');
  await page.keyboard.press('Tab');
  await page.keyboard.press('Tab');
  await page.keyboard.press('Tab');
  await page.keyboard.press('Tab');
  const token = page.locator('[data-edit="config"]');
  const tip = page.getByRole('tooltip');
  await expect(token).toBeFocused();
  await expect(tip).toBeVisible();
  await expect(tip.locator('span')).toHaveCSS('animation-name', 'none');
  await page.keyboard.press('Escape');
  await expect(tip).toHaveCount(0);
  await expect(token).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.locator('#editor')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.locator('#editor')).toHaveCount(0);
  await expect(token).toBeFocused();
  const key = page.locator('.primary-action-button');
  await key.hover();
  const tint = () => key.evaluate(el => getComputedStyle(el).backgroundColor);
  const before = await tint();
  await page.mouse.down();
  await expect.poll(tint).not.toBe(before);
  await expect(key).toHaveAttribute('data-down', 'true');
  await expect(key).toHaveCSS('transform', 'none');
  await page.mouse.up();
});

test('提示先响应 Esc，不丢弃高级参数草稿', async ({ page }) => {
  await page.goto('/');
  await page.locator('[data-edit="more"]').click();
  await page.evaluate(() => {
    document.getElementById('more-config-exclude')?.scrollIntoView({ block: 'center' });
    return new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
  });
  const include = page.getByLabel('只保留包含这些词的节点');
  await include.fill('fixture');
  await page.keyboard.press('Tab');
  await expect(page.getByRole('tooltip')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('tooltip')).toHaveCount(0);
  await expect(include).toHaveValue('fixture', { timeout: 1000 });
  await page.keyboard.press('Escape');
  await expect(page.locator('#editor')).toHaveCount(0);
});

test.describe('触屏', () => {
  test.use({ hasTouch: true, isMobile: true });
  test('一次点按直接展开，在禁用按钮上不弹提示', async ({ page }) => {
    await page.goto('/');
    const summary = page.locator('.local-config summary');
    await summary.tap();
    await expect(page.locator('.local-config')).toHaveAttribute('open', '');
    await expect(page.getByRole('tooltip')).toHaveCount(0);
    const preview = page.getByRole('button', { name: '预览本地处理' });
    await expect(preview).toBeDisabled();
    await preview.tap({ force: true });
    await page.waitForTimeout(400);
    await expect(page.getByRole('tooltip')).toHaveCount(0);
    await expect(page.locator('.local-config [role="status"]')).toHaveCount(0);
  });
});
