import assert from 'node:assert/strict';

export async function controlStyle(locator, properties, pseudo = null) {
  return locator.evaluate(async (el, { properties, pseudo }) => {
    await Promise.all(el.getAnimations().map(animation => animation.finished));
    const style = getComputedStyle(el, pseudo);
    return Object.fromEntries(properties.map(key => [key, style[key]]));
  }, { properties, pseudo });
}

export async function checkFieldSizes(fields) {
  const sizes = await fields.evaluateAll(elements => elements.map(el => {
    const style = getComputedStyle(el);
    return [style.height, style.borderRadius, style.fontSize];
  }));
  assert.ok(sizes.length >= 2, String(fields));
  for (const size of sizes) assert.deepEqual(size, ['38px', '8px', '14px'], String(fields));
}

export async function checkNumericFont(locator) {
  const { family, uiFamily, numeric } = await locator.evaluate(el => {
    const style = getComputedStyle(el);
    return {
      family: style.fontFamily,
      uiFamily: getComputedStyle(document.body).fontFamily,
      numeric: style.fontVariantNumeric,
    };
  });
  assert.equal(family, uiFamily, `${locator} 应使用界面字体`);
  assert.equal(numeric, 'tabular-nums', `${locator} 的数字应等宽对齐`);
}
