/* 首次初始化页脚本：校验部署交接码并创建管理员账号。 */
(function () {
  'use strict';

  var form = document.getElementById('setup-form');
  var codeInput = document.getElementById('setup-code');
  var usernameInput = document.getElementById('setup-username');
  var passwordInput = document.getElementById('setup-password');
  var confirmInput = document.getElementById('setup-confirm');
  var submitBtn = document.getElementById('setup-btn');
  var errorBox = document.getElementById('setup-error');
  var errorText = document.getElementById('setup-error-text');

  function showError(msg) {
    errorText.textContent = msg;
    errorBox.classList.add('show');
  }

  function clearError() {
    errorBox.classList.remove('show');
    errorText.textContent = '';
  }

  function validate(username, password, confirm) {
    if (!codeInput.value.trim()) {
      return '请输入部署交接码';
    }
    if (!/^[A-Za-z0-9_.-]{3,32}$/.test(username)) {
      return '用户名需要 3～32 位，只能包含字母、数字、下划线、点和短横线';
    }
    if (password.length < 10) {
      return '密码至少需要 10 个字符';
    }
    if (password.length > 128) {
      return '密码不能超过 128 个字符';
    }
    var hasLetter = /[A-Za-z\u4e00-\u9fa5]/.test(password);
    var hasDigit = /[0-9]/.test(password);
    var hasSymbol = /[^A-Za-z0-9\u4e00-\u9fa5]/.test(password);
    var categories = (hasLetter ? 1 : 0) + (hasDigit ? 1 : 0) + (hasSymbol ? 1 : 0);
    if (categories < 2) {
      return '密码需要至少包含字母、数字、符号中的两类';
    }
    if (password !== confirm) {
      return '两次输入的密码不一致';
    }
    return '';
  }

  form.addEventListener('submit', function (e) {
    e.preventDefault();
    clearError();
    var code = codeInput.value.trim();
    var username = usernameInput.value.trim();
    var password = passwordInput.value;
    var confirm = confirmInput.value;
    var localError = validate(username, password, confirm);
    if (localError) {
      showError(localError);
      return;
    }
    submitBtn.disabled = true;
    submitBtn.textContent = '正在创建账号…';
    fetch('/setup', {
      method: 'POST',
      credentials: 'include',
      headers: {
        'Content-Type': 'application/json',
        'X-Requested-With': 'XMLHttpRequest'
      },
      body: JSON.stringify({
        setup_code: code,
        username: username,
        password: password
      })
    })
      .then(function (resp) {
        return resp
          .json()
          .catch(function () {
            return {};
          })
          .then(function (data) {
            return { resp: resp, data: data };
          });
      })
      .then(function (result) {
        if (result.resp.ok && result.data.ok) {
          window.location.href = '/setup-wizard';
          return;
        }
        showError(result.data.error || ('初始化失败（HTTP ' + result.resp.status + '）'));
      })
      .catch(function () {
        showError('网络异常，请检查网络连接后重试');
      })
      .then(function () {
        submitBtn.disabled = false;
        submitBtn.textContent = '创建管理员并继续';
      });
  });

  var toggleButtons = document.querySelectorAll('[data-toggle-for]');
  toggleButtons.forEach(function (btn) {
    btn.addEventListener('click', function () {
      var target = document.getElementById(btn.getAttribute('data-toggle-for'));
      if (!target) {
        return;
      }
      var show = target.type === 'password';
      target.type = show ? 'text' : 'password';
      btn.setAttribute('aria-label', show ? '隐藏密码' : '显示密码');
    });
  });
})();
