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

export async function checkCompactActions(scope) {
  const actions = await scope.locator('.text-button:visible').evaluateAll(elements => elements.map(el => {
    const style = getComputedStyle(el);
    return {
      text: el.textContent.trim(), height: el.getBoundingClientRect().height,
      border: parseFloat(style.borderTopWidth), radius: style.borderRadius, fill: style.backgroundColor,
    };
  }));
  assert.ok(actions.length, String(scope));
  for (const action of actions) {
    assert.ok(action.height >= 34, action.text);
    // WebView2 在 Windows 125% 缩放下会把 1px 描边对齐为 0.8 个 CSS 像素。
    assert.ok(action.border > 0 && action.border <= 1, action.text);
    assert.equal(action.radius, '8px', action.text);
    assert.notEqual(action.fill, 'rgba(0, 0, 0, 0)', action.text);
  }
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
