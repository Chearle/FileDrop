"use strict";

const form = document.querySelector("#login-form");
const password = document.querySelector("#password");
const submit = document.querySelector("#login-submit");
const errorText = document.querySelector("#login-error");
const toggle = document.querySelector("#toggle-password");

const nextURL = () => {
  const requested = new URLSearchParams(location.search).get("next");
  if (requested && requested.startsWith("/") && !requested.startsWith("//")) {
    return requested;
  }
  if (location.pathname === "/login") return "/";
  return `${location.pathname}${location.search}`;
};

toggle.addEventListener("click", () => {
  const visible = password.type === "text";
  password.type = visible ? "password" : "text";
  toggle.textContent = visible ? "显示" : "隐藏";
});

form.addEventListener("submit", async event => {
  event.preventDefault();
  errorText.textContent = "";
  submit.disabled = true;
  submit.textContent = "正在验证…";
  try {
    const response = await fetch("/api/login", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ password: password.value })
    });
    const payload = await response.json();
    if (!response.ok) throw new Error(payload.error || "登录失败");
    location.replace(nextURL());
  } catch (error) {
    errorText.textContent = error.message;
    password.select();
  } finally {
    submit.disabled = false;
    submit.textContent = "安全登录";
  }
});
