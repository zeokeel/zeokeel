import { describe, expect, it } from 'vitest'
import { httpUrl, isHttpUrl, loginNext, loginReturnTo, safeNext, trimTrailingSlashes } from './url.ts'

describe('safeNext（登录回跳白名单）', () => {
  it('只允许站内相对路径', () => {
    for (const ok of ['/', '/apps/x', '/a/crm?tab=1#top', '/login?next=%2Fapps']) {
      expect(safeNext(ok)).toBe(ok)
    }
  })

  it('拒绝协议相对地址、反斜杠、绝对 URL、非 http(s) 协议与空值', () => {
    for (const bad of [
      null,
      undefined,
      '',
      '//evil.com',
      '//evil.com/path',
      '/\\evil.com',
      '/\\\\evil.com',
      '\\\\evil.com',
      'https://evil.com',
      'http://evil.com',
      'javascript:alert(1)',
      'data:text/html,<script>alert(1)</script>',
      ' ftp://evil.com',
      ' /apps/x',
      'apps/x',
      '\\evil.com',
    ]) {
      expect(safeNext(bad)).toBe('/')
    }
  })

  it('兼容 URLSearchParams.get 返回的 string | null', () => {
    expect(safeNext(new URLSearchParams('next=%2Fapps%2Fx').get('next'))).toBe('/apps/x')
    expect(safeNext(new URLSearchParams('next=//evil').get('next'))).toBe('/')
  })
})

describe('loginReturnTo / loginNext（returnTo 优先，兼容旧参数 next）', () => {
  it.each([
    ['?returnTo=%2Fa%2Fcrm%2Fobjects%2Fdeal', '/a/crm/objects/deal'],
    ['?next=%2Fapps%2Fx', '/apps/x'],
    ['?returnTo=%2Ft%2Fcrm&next=%2Fx', '/t/crm'],
    ['?returnTo=https%3A%2F%2Fevil.example.com', '/'],
    ['?next=%2F%2Fevil.example.com', '/'],
    ['', '/'],
  ])('%s → %s', (search, want) => {
    const params = new URLSearchParams(search)
    expect(loginReturnTo(params)).toBe(want)
    expect(loginNext(params)).toBe(want)
  })
})

describe('isHttpUrl / httpUrl（http(s) 绝对地址校验）', () => {
  it('接受带主机名的 http / https 地址', () => {
    for (const ok of [
      'https://example.com',
      'http://example.com/v1/chat',
      'HTTP://EXAMPLE.COM',
      'http://localhost:8080/v1',
      'https://例子.测试/path',
    ]) {
      expect(isHttpUrl(ok)).toBe(true)
      expect(httpUrl(ok)).toBe(true)
    }
  })

  it('拒绝其他协议、协议相对地址、缺主机与非法地址', () => {
    for (const bad of [
      '',
      '   ',
      'example.com',
      'not a url',
      '//example.com',
      'ftp://example.com',
      'javascript:alert(1)',
      'data:text/plain,hi',
      'file:///etc/passwd',
      'http://',
      'https://',
    ]) {
      expect(isHttpUrl(bad)).toBe(false)
      expect(httpUrl(bad)).toBe(false)
    }
  })

  it('httpUrl 与 isHttpUrl 是同一实现', () => {
    expect(httpUrl).toBe(isHttpUrl)
  })

  it('trimTrailingSlashes 只去掉末尾斜杠，不修改其他字符', () => {
    expect(trimTrailingSlashes('https://zk.example.com///')).toBe('https://zk.example.com')
    expect(trimTrailingSlashes('/a/b/')).toBe('/a/b')
    expect(trimTrailingSlashes('')).toBe('')
    expect(trimTrailingSlashes('a/b')).toBe('a/b')
  })
})
