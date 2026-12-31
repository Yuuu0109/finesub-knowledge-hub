import assert from 'node:assert/strict';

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
