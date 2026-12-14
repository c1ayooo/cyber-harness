import { expect, test } from '@playwright/test'

// Force responses to complete after the profile changes. Even a transport
// which ignores cancellation must not repopulate the current profile.
test('model checks and lists stay with the profile and model that requested them', async ({ page }) => {
  await page.route('**/src/api.ts*', route => route.fulfill({ contentType: 'application/javascript', body: `
    export const llmConfigured = () => true, saveConfig = () => {}, testConn = () => {}
    export const getConfigStatus = async () => ({extensions:{}, llm:{
      activeProfile:'one', providers:['one','two'].map(id => ({id, name:id, model:'alias', provider:'openai', baseUrl:'https://'+id+'.test', proxy:''}))
    }})
    export const listLLMModels = () => new Promise(resolve => {window.finishList = resolve})
    export const testLLM = () => new Promise(resolve => {window.finishTest = resolve})
  ` }))
  await page.goto('/e2e/fixtures/model-settings.html')
  const list = page.getByRole('button', {name:'fetchModels'})
  const check = page.getByRole('button', {name:'testConnection'})
  await list.click()
  await check.click()
  await page.getByRole('button', {name:'two', exact:true}).click()
  await expect(list).toBeEnabled()
  await expect(check).toBeEnabled()
  await page.evaluate(() => {
    ;(window as any).finishList({ok:true, supported:true, models:['alias','stale-model']})
    ;(window as any).finishTest({ok:true, latencyMs:10, reply:'stale-answer'})
  })
  const input = page.locator('input[role=combobox]')
  await input.focus()
  await expect(page.getByText('stale-model')).toHaveCount(0)
  await expect(page.getByText(/stale-answer/)).toHaveCount(0)
  await check.click()
  await page.evaluate(() => (window as any).finishTest({ok:true, latencyMs:10, reply:'current-answer'}))
  await expect(page.getByText(/current-answer/)).toBeVisible()
  await input.fill('another-model')
  await expect(page.getByText(/current-answer/)).toHaveCount(0)
})
