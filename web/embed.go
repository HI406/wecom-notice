// Package web 内嵌管理页面的 HTML 模板与静态资源。
package web

import (
	"embed"
	"io/fs"
)

// FS 包含 templates/ 与 static/ 目录下的全部文件。
//
//go:embed templates/*.html static/*
var FS embed.FS

// ReadTemplate 读取指定名称的 HTML 模板。
//
// 参数：name 为不带 .html 后缀的模板名（signin/setup/app）。
// 返回值：模板字符串；读取失败返回 error。
func ReadTemplate(name string) (string, error) {
	b, err := fs.ReadFile(FS, "templates/"+name+".html")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// StaticFS 返回静态资源子文件系统（static 目录为根）。
//
// 参数：无。
// 返回值：子文件系统。
func StaticFS() fs.FS {
	sub, err := fs.Sub(FS, "static")
	if err != nil {
		return FS
	}
	return sub
}
