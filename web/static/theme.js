/* 主题与外观模块：提供多套配色预设、自定义双色渐变，并在首屏渲染前恢复用户上次选择。 */
(function (root) {
  'use strict';
  if (!root || !root.document) return;

  var STORAGE_KEY = 'wecom_theme_v1';
  var HEX_RE = /^#[0-9a-fA-F]{6}$/;
  var doc = root.document;

  // 内置配色预设：主色决定按钮/链接/开关，辅助色参与渐变与背景光晕。
  var PRESETS = [
    { id: 'forest', name: '青黛', desc: '默认 · 沉静耐看', accent: '#1f6f5c', secondary: '#4f9f8a', bg: '#f4f5f1' },
    { id: 'ocean', name: '海盐蓝', desc: '清爽 · 适合运维', accent: '#2563a6', secondary: '#4a90d9', bg: '#f1f5fa' },
    { id: 'dusk', name: '暮霞紫', desc: '柔和 · 偏夜色', accent: '#6d4aa8', secondary: '#a274d8', bg: '#f5f3fa' },
    { id: 'amber', name: '暖琥珀', desc: '温暖 · 高对比', accent: '#a15c07', secondary: '#dd912c', bg: '#faf6ef' },
    { id: 'rose', name: '樱粉', desc: '轻盈 · 偏柔和', accent: '#b04865', secondary: '#e48aa1', bg: '#fbf4f6' },
    { id: 'slate', name: '石墨灰', desc: '中性 · 极简', accent: '#3f4a56', secondary: '#6d8094', bg: '#f2f4f7' }
  ];

  var DEFAULT_STATE = { preset: 'forest', accent: PRESETS[0].accent, secondary: PRESETS[0].secondary };
  var current = readSaved();

  /**
   * 把 #rgb / #rrggbb 解析为 RGB 对象；非法输入返回 null。
   * 参数：hex 为颜色字符串；返回值：{r,g,b} 或 null。
   */
  function parseHex(hex) {
    var s = String(hex || '').trim();
    if (/^#[0-9a-fA-F]{3}$/.test(s)) {
      s = '#' + s[1] + s[1] + s[2] + s[2] + s[3] + s[3];
    }
    if (!HEX_RE.test(s)) return null;
    return { r: parseInt(s.slice(1, 3), 16), g: parseInt(s.slice(3, 5), 16), b: parseInt(s.slice(5, 7), 16) };
  }

  /**
   * 将 RGB 对象转为大写十六进制颜色。
   * 参数：rgb 为 {r,g,b}；返回值：如 #1F6F5C。
   */
  function toHex(rgb) {
    function p(n) { var v = Math.max(0, Math.min(255, Math.round(n))); return (v < 16 ? '0' : '') + v.toString(16); }
    return ('#' + p(rgb.r) + p(rgb.g) + p(rgb.b)).toUpperCase();
  }

  /**
   * 按比例混合两个颜色：amount 为 0 返回 base，为 1 返回 tint。
   * 参数：base 与 tint 为十六进制颜色；amount 为 0～1 的数值。
   * 返回值：混合后的十六进制颜色。
   */
  function mix(base, tint, amount) {
    var a = parseHex(base) || { r: 255, g: 255, b: 255 };
    var b = parseHex(tint) || a;
    var t = Math.max(0, Math.min(1, Number(amount) || 0));
    return toHex({ r: a.r + (b.r - a.r) * t, g: a.g + (b.g - a.g) * t, b: a.b + (b.b - a.b) * t });
  }

  /**
   * 计算相对亮度，用于决定主色上的文字用深色还是白色。
   * 参数：hex 为十六进制颜色；返回值：0～1 亮度。
   */
  function luminance(hex) {
    var rgb = parseHex(hex) || { r: 31, g: 111, b: 92 };
    function channel(v) {
      var c = v / 255;
      return c <= 0.03928 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4);
    }
    return 0.2126 * channel(rgb.r) + 0.7152 * channel(rgb.g) + 0.0722 * channel(rgb.b);
  }

  /**
   * 读取本地保存的主题设置；解析失败或内容非法时回退到默认主题。
   * 参数：无；返回值：主题状态对象。
   */
  function readSaved() {
    try {
      var raw = root.localStorage && root.localStorage.getItem(STORAGE_KEY);
      if (!raw) return Object.assign({}, DEFAULT_STATE);
      var saved = JSON.parse(raw);
      if (!saved || typeof saved !== 'object') return Object.assign({}, DEFAULT_STATE);
      if (saved.preset === 'custom' && HEX_RE.test(saved.accent || '') && HEX_RE.test(saved.secondary || '')) {
        return { preset: 'custom', accent: saved.accent.toUpperCase(), secondary: saved.secondary.toUpperCase() };
      }
      var found = PRESETS.filter(function (p) { return p.id === saved.preset; })[0];
      if (found) return { preset: found.id, accent: found.accent, secondary: found.secondary };
    } catch (e) {
      console.warn('读取主题设置失败，已使用默认主题', e);
    }
    return Object.assign({}, DEFAULT_STATE);
  }

  /**
   * 将主题状态写入 CSS 变量与浏览器主题色。
   * 参数：state 为主题状态；persist 为 true 时写入 localStorage。
   * 返回值：无。
   */
  function applyState(state, persist) {
    var preset = PRESETS.filter(function (p) { return p.id === state.preset; })[0];
    var accent = (preset ? preset.accent : state.accent) || DEFAULT_STATE.accent;
    var secondary = (preset ? preset.secondary : state.secondary) || DEFAULT_STATE.secondary;
    var baseBg = (preset && preset.bg) || mix('#f6f7f5', accent, 0.035);
    var accentRgb = parseHex(accent) || { r: 31, g: 111, b: 92 };
    var secondaryRgb = parseHex(secondary) || { r: 79, g: 159, b: 138 };
    var bgRgb = parseHex(mix(baseBg, accent, 0.03)) || { r: 244, g: 245, b: 241 };
    var soft = mix('#ffffff', accent, 0.13);
    var softer = mix('#ffffff', accent, 0.06);
    var strong = mix(accent, '#000000', 0.18);
    var surface2 = mix('#ffffff', accent, 0.035);
    var contrast = luminance(accent) > 0.58 ? '#14201b' : '#ffffff';
    var style = doc.documentElement.style;
    var vars = {
      '--accent': accent,
      '--accent-rgb': accentRgb.r + ', ' + accentRgb.g + ', ' + accentRgb.b,
      '--accent-strong': strong,
      '--accent-soft': soft,
      '--accent-softer': softer,
      '--accent-contrast': contrast,
      '--secondary': secondary,
      '--secondary-rgb': secondaryRgb.r + ', ' + secondaryRgb.g + ', ' + secondaryRgb.b,
      '--accent-gradient': 'linear-gradient(135deg, ' + accent + ' 0%, ' + secondary + ' 100%)',
      '--bg': mix(baseBg, accent, 0.03),
      '--bg-soft': mix(baseBg, '#ffffff', 0.55),
      '--surface-2': surface2,
      '--surface-3': mix(surface2, accent, 0.06),
      '--control-bg': mix('#ffffff', accent, 0.15),
      '--sidebar-bg': 'rgba(' + bgRgb.r + ', ' + bgRgb.g + ', ' + bgRgb.b + ', 0.86)',
      '--topbar-bg': 'rgba(' + bgRgb.r + ', ' + bgRgb.g + ', ' + bgRgb.b + ', 0.80)',
      '--bg-glow-1': 'rgba(' + accentRgb.r + ', ' + accentRgb.g + ', ' + accentRgb.b + ', 0.15)',
      '--bg-glow-2': 'rgba(' + secondaryRgb.r + ', ' + secondaryRgb.g + ', ' + secondaryRgb.b + ', 0.13)',
      '--auth-glow-1': mix('#ffffff', accent, 0.38),
      '--auth-glow-2': mix('#ffffff', secondary, 0.34),
      '--auth-orb': mix('#ffffff', accent, 0.26),
      '--chart-1': accent,
      '--chart-2': secondary,
      '--scrollbar-thumb': 'rgba(' + accentRgb.r + ', ' + accentRgb.g + ', ' + accentRgb.b + ', 0.24)',
      '--scrollbar-thumb-hover': 'rgba(' + accentRgb.r + ', ' + accentRgb.g + ', ' + accentRgb.b + ', 0.40)'
    };
    Object.keys(vars).forEach(function (key) { style.setProperty(key, vars[key]); });
    doc.documentElement.setAttribute('data-theme', state.preset || 'forest');
    doc.documentElement.style.colorScheme = 'light';
    var meta = doc.querySelector('meta[name="theme-color"]');
    if (!meta) {
      meta = doc.createElement('meta');
      meta.setAttribute('name', 'theme-color');
      doc.head.appendChild(meta);
    }
    meta.setAttribute('content', accent);
    current = { preset: state.preset || 'forest', accent: accent, secondary: secondary };
    if (persist) {
      try {
        root.localStorage.setItem(STORAGE_KEY, JSON.stringify(current));
      } catch (e) {
        console.warn('保存主题设置失败', e);
      }
    }
    try {
      doc.dispatchEvent(new root.CustomEvent('wc-theme-change', { detail: current }));
    } catch (e) { /* 旧浏览器不支持 CustomEvent 构造时忽略 */ }
  }

  /**
   * 应用内置预设并保存。
   * 参数：presetId 为预设 ID；返回值：是否成功。
   */
  function applyPreset(presetId) {
    var preset = PRESETS.filter(function (p) { return p.id === presetId; })[0];
    if (!preset) return false;
    applyState({ preset: preset.id, accent: preset.accent, secondary: preset.secondary }, true);
    return true;
  }

  /**
   * 应用自定义主色与渐变辅助色并保存。
   * 参数：accent 与 secondary 为十六进制颜色；返回值：是否成功。
   */
  function applyCustom(accent, secondary) {
    var a = parseHex(accent);
    var s = parseHex(secondary);
    if (!a || !s) return false;
    applyState({ preset: 'custom', accent: toHex(a), secondary: toHex(s) }, true);
    return true;
  }

  /**
   * 打开外观设置对话框，支持预设色卡与自定义双色渐变。
   * 参数：onChange 为可选回调，在主题变化后触发。
   * 返回值：无。
   */
  function openPicker(onChange) {
    closePicker();
    var presetCards = PRESETS.map(function (p) {
      var active = current.preset === p.id;
      return '<button type="button" class="theme-option' + (active ? ' is-active' : '') + '" data-theme-preset="' + p.id + '" aria-pressed="' + (active ? 'true' : 'false') + '">' +
        '<span class="theme-swatch" style="background:linear-gradient(135deg,' + p.accent + ',' + p.secondary + ')"></span>' +
        '<strong>' + p.name + '</strong><span>' + p.desc + '</span></button>';
    }).join('');
    var accent = current.accent || DEFAULT_STATE.accent;
    var secondary = current.secondary || DEFAULT_STATE.secondary;
    var backdrop = doc.createElement('div');
    backdrop.className = 'theme-dialog-backdrop';
    backdrop.innerHTML =
      '<div class="theme-dialog" role="dialog" aria-modal="true" aria-labelledby="theme-dialog-title">' +
      '<div class="theme-dialog-head"><div><h2 class="theme-dialog-title" id="theme-dialog-title">外观与配色</h2>' +
      '<p class="theme-dialog-sub">选择一套预设主题，或自己搭配主色与渐变辅助色。设置只保存在当前浏览器里，登录页也会同步使用。</p></div>' +
      '<button class="icon-btn" type="button" data-theme-close aria-label="关闭">✕</button></div>' +
      '<h3 class="theme-section-title">预设配色</h3>' +
      '<div class="theme-grid" role="group" aria-label="预设配色">' + presetCards + '</div>' +
      '<h3 class="theme-section-title">自定义渐变</h3>' +
      '<div class="theme-custom' + (current.preset === 'custom' ? ' is-active' : '') + '" id="theme-custom">' +
      '<div class="theme-custom-row">' +
      '<div class="theme-color-field"><input type="color" id="theme-accent-input" value="' + accent + '" aria-label="主色"><label for="theme-accent-input">主色<small>按钮、链接与开关</small></label></div>' +
      '<div class="theme-color-field"><input type="color" id="theme-secondary-input" value="' + secondary + '" aria-label="渐变辅助色"><label for="theme-secondary-input">渐变辅助色<small>与主色组成按钮和光晕渐变</small></label></div>' +
      '</div>' +
      '<div class="theme-preview"><span class="theme-preview-strip" aria-hidden="true"></span><button class="btn btn-primary btn-sm" type="button" tabindex="-1">主按钮预览</button><span class="badge accent">标签</span></div>' +
      '</div>' +
      '<div class="theme-dialog-actions"><button class="btn btn-ghost btn-sm" type="button" id="theme-reset">恢复默认配色</button>' +
      '<button class="btn btn-primary" type="button" data-theme-close>完成</button></div>' +
      '</div>';
    doc.body.appendChild(backdrop);

    function syncButtons() {
      backdrop.querySelectorAll('[data-theme-preset]').forEach(function (btn) {
        var active = btn.getAttribute('data-theme-preset') === current.preset;
        btn.classList.toggle('is-active', active);
        btn.setAttribute('aria-pressed', active ? 'true' : 'false');
      });
      var customBox = backdrop.querySelector('#theme-custom');
      if (customBox) customBox.classList.toggle('is-active', current.preset === 'custom');
      var ai = backdrop.querySelector('#theme-accent-input');
      var si = backdrop.querySelector('#theme-secondary-input');
      if (ai) ai.value = current.accent || DEFAULT_STATE.accent;
      if (si) si.value = current.secondary || DEFAULT_STATE.secondary;
    }

    function notify() {
      if (typeof onChange === 'function') {
        try { onChange(current); } catch (e) { console.warn('主题变化回调失败', e); }
      }
    }

    backdrop.addEventListener('click', function (e) {
      if (e.target === backdrop || (e.target.closest && e.target.closest('[data-theme-close]'))) {
        closePicker();
        return;
      }
      var presetBtn = e.target.closest ? e.target.closest('[data-theme-preset]') : null;
      if (presetBtn) {
        applyPreset(presetBtn.getAttribute('data-theme-preset'));
        syncButtons();
        notify();
      }
    });
    var accentInput = backdrop.querySelector('#theme-accent-input');
    var secondaryInput = backdrop.querySelector('#theme-secondary-input');
    var onColorInput = function () {
      if (!accentInput || !secondaryInput) return;
      if (applyCustom(accentInput.value, secondaryInput.value)) {
        syncButtons();
        notify();
      }
    };
    if (accentInput) accentInput.addEventListener('input', onColorInput);
    if (secondaryInput) secondaryInput.addEventListener('input', onColorInput);
    var resetBtn = backdrop.querySelector('#theme-reset');
    if (resetBtn) {
      resetBtn.addEventListener('click', function () {
        applyPreset('forest');
        syncButtons();
        notify();
      });
    }
    var keyHandler = function (e) { if (e.key === 'Escape') closePicker(); };
    doc.addEventListener('keydown', keyHandler);
    backdrop._themeKeyHandler = keyHandler;
    var focusEl = backdrop.querySelector('[data-theme-preset].is-active') || backdrop.querySelector('[data-theme-close]');
    if (focusEl) setTimeout(function () { try { focusEl.focus(); } catch (e) {} }, 30);
    if (typeof onChange === 'function') onChange(current);
  }

  /**
   * 关闭外观设置对话框并清理键盘监听。
   * 参数：无；返回值：无。
   */
  function closePicker() {
    var old = doc.querySelector('.theme-dialog-backdrop');
    if (!old) return;
    if (old._themeKeyHandler) doc.removeEventListener('keydown', old._themeKeyHandler);
    if (old.parentNode) old.parentNode.removeChild(old);
  }

  /**
   * 注册 Service Worker，为 PWA 安装与静态资源离线缓存做准备。
   * 参数：无；返回值：无。
   */
  function registerServiceWorker() {
    if (!('serviceWorker' in root.navigator)) return;
    try {
      // 构建器把 __SW_HASH__ 替换为本次 Service Worker 的内容摘要。
      // 根路径 /sw.js 会被旧版 CDN 缓存，版本化路径可让已安装 PWA 及时更新。
      root.navigator.serviceWorker.register('/assets/sw.__SW_HASH__.js', { scope: '/' }).catch(function (err) {
        console.warn('Service Worker 注册失败（不影响正常使用）', err);
      });
    } catch (e) {
      console.warn('Service Worker 不可用', e);
    }
  }

  // 首次执行：恢复上次主题并注册 Service Worker。
  try {
    applyState(current, false);
  } catch (e) {
    console.warn('初始化主题失败，使用默认样式', e);
  }
  if (doc.readyState === 'complete') registerServiceWorker();
  else root.addEventListener('load', registerServiceWorker, { once: true });

  root.WCTheme = {
    presets: PRESETS,
    getCurrent: function () { return Object.assign({}, current); },
    applyPreset: applyPreset,
    applyCustom: applyCustom,
    openPicker: openPicker,
    closePicker: closePicker
  };
})(typeof window !== 'undefined' ? window : null);
