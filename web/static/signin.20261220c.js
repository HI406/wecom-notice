/* 登录页脚本：加载阿里云 ESA AI 验证码（一点即过）并提交登录。 */
(function () {
  'use strict';

  // 标记脚本构建版本，便于部署后确认浏览器实际执行的是哪个构建。
  document.documentElement.setAttribute('data-signin-build', '20261220c');

  var form = document.getElementById('login-form');
  var usernameInput = document.getElementById('username');
  var passwordInput = document.getElementById('password');
  var totpInput = document.getElementById('totp-code');
  var loginBtn = document.getElementById('login-btn');
  var errorBox = document.getElementById('login-error');
  var errorText = document.getElementById('login-error-text');
  var note = document.getElementById('captcha-note');
  var toggleBtn = document.getElementById('toggle-password');

  var captchaConfig = null;
  var captchaInstance = null;
  var loginMode = 'loading'; // loading | esa | dev | bypass | disabled
  var busy = false;

  var VERIFY_CODE_MESSAGES = {
    T001: '验证通过',
    F003: '人机验证参数解析失败，请重新验证',
    F005: '验证码场景 ID 不存在，请检查 ESA 控制台规则配置',
    F017: '人机验证数据被修改，请重新验证',
    F018: '人机验证数据已被使用，请重新验证',
    F019: '人机验证已超时，请重新验证',
    F020: '人机验证票据不匹配，请重新验证',
    F021: '验证码场景不一致，请检查 ESA 配置'
  };

  function showError(msg) {
    errorText.textContent = msg;
    errorBox.classList.add('show');
  }

  function clearError() {
    errorBox.classList.remove('show');
    errorText.textContent = '';
  }

  function showNote(type, msg) {
    note.hidden = false;
    note.className = 'captcha-note' + (type ? ' ' + type : '');
    note.textContent = msg;
  }

  // ESA/SDK 的错误对象可能包含 code/msg 等字段；只提取短诊断字段，不把原始对象或验证票据写入页面。
  function captchaErrorDetail(info) {
    if (!info) {
      return '';
    }
    if (typeof info === 'string') {
      return info.replace(/\s+/g, ' ').slice(0, 120);
    }
    if (typeof info !== 'object') {
      return '';
    }
    var code = info.code || info.errorCode || info.error_code || info.resultCode || '';
    var msg = info.msg || info.message || info.errorMessage || info.error_message || info.tip || '';
    var detail = [String(code), String(msg)].filter(function (v) { return v && v !== 'undefined' && v !== 'null'; }).join('：');
    return detail.replace(/\s+/g, ' ').slice(0, 160);
  }

  function setBusy(value) {
    busy = value;
    loginBtn.disabled = value || loginMode === 'disabled';
    loginBtn.textContent = value ? '登录中…' : '登录';
  }

  function refreshCaptcha() {
    if (captchaInstance && typeof captchaInstance.refresh === 'function') {
      try {
        captchaInstance.refresh();
      } catch (e) {
        // 忽略刷新异常，下一次点击会重新触发验证
      }
    }
  }

  function loadCaptchaScript() {
    return new Promise(function (resolve, reject) {
      if (window.initAliyunCaptcha) {
        resolve();
        return;
      }
      window.AliyunCaptchaConfig = {
        region: captchaConfig.region || 'cn',
        prefix: captchaConfig.prefix
      };
      var script = document.createElement('script');
      script.type = 'text/javascript';
      script.src = 'https://o.alicdn.com/captcha-frontend/aliyunCaptcha/AliyunCaptcha.js';
      script.async = true;
      script.onload = function () {
        if (window.initAliyunCaptcha) {
          resolve();
        } else {
          reject(new Error('验证码脚本加载异常'));
        }
      };
      script.onerror = function () {
        reject(new Error('验证码脚本加载失败'));
      };
      document.head.appendChild(script);
    });
  }

  function initCaptcha() {
    var slideWidth = Math.min(360, Math.max(320, window.innerWidth - 96));
    window.initAliyunCaptcha({
      SceneId: captchaConfig.sceneId,
      mode: 'popup',
      element: '#captcha-element',
      button: '#login-btn',
      success: function (captchaVerifyParam) {
        performLogin(captchaVerifyParam || '');
      },
      fail: function (result) {
        var detail = captchaErrorDetail(result);
        if (detail) {
          try { console.warn('[ESA captcha] fail: ' + detail); } catch (e) { /* 忽略控制台不可用 */ }
        }
        showError('人机验证未通过，请按提示再试一次' + (detail ? '（' + detail + '）' : ''));
        showNote('err', '人机验证未通过。请重试；若持续失败，请把上面的错误信息反馈给管理员。');
      },
      getInstance: function (instance) {
        captchaInstance = instance;
      },
      server: ['captcha-esa-open.aliyuncs.com', 'captcha-esa-open-b.aliyuncs.com'],
      slideStyle: { width: slideWidth, height: 40 },
      language: 'cn',
      delayBeforeSuccess: false,
      timeout: 8000,
      showErrorTip: true,
      onError: function (errorInfo) {
        var detail = captchaErrorDetail(errorInfo);
        if (detail) {
          try { console.warn('[ESA captcha] init error: ' + detail); } catch (e) { /* 忽略控制台不可用 */ }
        }
        showError('验证码组件加载失败，请刷新页面重试' + (detail ? '（' + detail + '）' : ''));
        showNote('err', '验证码组件加载失败，请检查网络或 ESA 控制台规则后刷新页面重试。');
      }
    });
  }

  function performLogin(captchaVerifyParam) {
    if (busy) {
      return;
    }
    clearError();
    var username = usernameInput.value.trim();
    var password = passwordInput.value;
    if (!username || !password) {
      showError('请输入用户名和密码');
      refreshCaptcha();
      return;
    }
    if (loginMode === 'disabled') {
      showError('登录人机验证尚未配置，暂时无法登录');
      return;
    }

    // 管理员在后台关闭 ESA AI 验证时，走应用内免验证入口（该入口在人机验证开启时会拒绝请求）。
    var url = loginMode === 'bypass' ? '/api/public/login' : '/login';
    var headers = {
      'Content-Type': 'application/json',
      'X-Requested-With': 'XMLHttpRequest'
    };
    if (captchaVerifyParam) {
      url += '?captcha_verify_param=' + encodeURIComponent(captchaVerifyParam);
      headers['captcha-verify-param'] = captchaVerifyParam;
    }

    setBusy(true);
    fetch(url, {
      method: 'POST',
      credentials: 'include',
      headers: headers,
      body: JSON.stringify({ username: username, password: password, totp_code: totpInput ? totpInput.value.trim() : '' })
    })
      .then(function (resp) {
        var verifyCode = resp.headers.get('X-Captcha-Verify-Code');
        return resp
          .json()
          .catch(function () {
            return null;
          })
          .then(function (data) {
            return { resp: resp, data: data || {}, verifyCode: verifyCode };
          });
      })
      .then(function (result) {
        var code = result.verifyCode;
        if (code && code !== 'T001' && code !== 'T005' && code !== 'T006') {
          showError(VERIFY_CODE_MESSAGES[code] || ('人机验证未通过（' + code + '），请重试'));
          refreshCaptcha();
          return;
        }
        if (result.resp.ok && result.data.ok) {
          showNote('ok', '登录成功，正在进入…');
          var next = new URLSearchParams(window.location.search).get('next');
          var target = '/';
          if (next && next.charAt(0) === '/' && next.charAt(1) !== '/') {
            target = next;
          }
          window.location.href = target;
          return;
        }
        showError(result.data.error || ('登录失败（HTTP ' + result.resp.status + '）'));
        refreshCaptcha();
      })
      .catch(function () {
        showError('网络异常，请检查网络连接后重试');
        refreshCaptcha();
      })
      .then(function () {
        if (!document.hidden) {
          setBusy(false);
        }
      });
  }

  function bindDevMode() {
    loginMode = 'dev';
    showNote('', '开发测试模式：已开启验证码旁路（仅本地测试使用，生产环境请关闭 DEV_MODE）。');
    loginBtn.addEventListener('click', function () {
      performLogin('');
    });
  }

  // 管理员在后台「系统设置」关闭 ESA AI 验证时：隐藏验证码组件，直接提交账号密码登录。
  function bindBypassMode() {
    loginMode = 'bypass';
    var el = document.getElementById('captcha-element');
    if (el) { el.hidden = true; el.style.display = 'none'; }
    showNote('warn', '管理员已在后台暂时关闭 ESA AI 人机验证（仅建议测试期间使用）。输入账号密码即可登录，正式上线前请到系统设置重新开启。');
    loginBtn.addEventListener('click', function () {
      performLogin('');
    });
  }

  function init() {
    fetch('/api/public/captcha-config', { credentials: 'same-origin' })
      .then(function (resp) {
        if (!resp.ok) {
          throw new Error('HTTP ' + resp.status);
        }
        return resp.json();
      })
      .then(function (cfg) {
        captchaConfig = cfg || {};
        if (captchaConfig.enabled === false) {
          bindBypassMode();
          return;
        }
        if (captchaConfig.devBypass) {
          bindDevMode();
          return;
        }
        if (!captchaConfig.configured) {
          loginMode = 'disabled';
          loginBtn.disabled = true;
          showNote('err', '登录人机验证还没有配置。请管理员检查 .env 里的 ESA_CAPTCHA_PREFIX 与 ESA_CAPTCHA_SCENE_ID。');
          return;
        }
        loginMode = 'loading';
        showNote('', '正在加载人机验证组件…');
        loadCaptchaScript()
          .then(function () {
            loginMode = 'esa';
            note.hidden = true;
            initCaptcha();
          })
          .catch(function () {
            loginMode = 'disabled';
            loginBtn.disabled = true;
            showNote('err', '人机验证组件加载失败，请检查服务器网络后刷新页面重试。');
          });
      })
      .catch(function () {
        loginMode = 'disabled';
        loginBtn.disabled = true;
        showNote('err', '无法读取验证码配置，请刷新页面重试。');
      });
  }

  form.addEventListener('submit', function (e) {
    e.preventDefault();
    if (loginMode === 'dev' || loginMode === 'bypass') {
      performLogin('');
      return;
    }
    if (loginMode === 'esa') {
      if (captchaInstance && typeof captchaInstance.show === 'function') {
        try {
          captchaInstance.show();
          return;
        } catch (err) {
          // 回退为点击按钮触发
        }
      }
      loginBtn.click();
    }
  });

  if (toggleBtn) {
    toggleBtn.addEventListener('click', function () {
      var show = passwordInput.type === 'password';
      passwordInput.type = show ? 'text' : 'password';
      toggleBtn.setAttribute('aria-label', show ? '隐藏密码' : '显示密码');
    });
  }

  init();
})();
