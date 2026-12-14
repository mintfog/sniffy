import { act, render, screen } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { usePrefs } from '../prefs'
import { BodyViewer } from './BodyViewer'

const format = vi.hoisted(() => ({ prettyCalls: 0 }))

vi.mock('../lib/format', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/format')>()
  return {
    ...actual,
    prettyJson: (content: string) => {
      format.prettyCalls++
      return actual.prettyJson(content)
    },
  }
})

const body = JSON.stringify({ items: Array.from({ length: 50 }, (_, i) => ({ id: i, name: `item-${i}` })) })

let rerenderParent: () => void

function Parent({ text }: { text: string }) {
  const [tick, setTick] = useState(0)
  rerenderParent = () => setTick((n) => n + 1)
  return (
    <div data-tick={tick}>
      <BodyViewer body={text} kind="json" rowId="row" source="response" loading={false} />
    </div>
  )
}

beforeEach(() => {
  format.prettyCalls = 0
})

afterEach(() => {
  usePrefs.setState({ bodyMode: 'tree' })
})

test.each(['tree', 'raw', 'hex'] as const)('父组件重渲染而正文不变时，%s 视图不重新格式化正文', (mode) => {
  usePrefs.setState({ bodyMode: mode })
  render(<Parent text={body} />)
  const calls = format.prettyCalls
  expect(calls).toBe(1)

  for (let i = 0; i < 5; i++) act(() => rerenderParent())

  expect(format.prettyCalls).toBe(calls)
})

test('正文变化时重新渲染出新内容', () => {
  usePrefs.setState({ bodyMode: 'raw' })
  const { rerender } = render(<Parent text={'{"a":1}'} />)
  expect(screen.getByText('"a":')).toBeTruthy()

  rerender(<Parent text={'{"b":2}'} />)

  expect(screen.getByText('"b":')).toBeTruthy()
  expect(screen.queryByText('"a":')).toBeNull()
})

test('切换查看模式后按新模式渲染', () => {
  usePrefs.setState({ bodyMode: 'raw' })
  render(<Parent text={'{"a":1}'} />)
  expect(screen.getByText('"a":')).toBeTruthy()

  act(() => usePrefs.setState({ bodyMode: 'hex' }))

  expect(screen.queryByText('"a":')).toBeNull()
  expect(screen.getByText(/^00000000 7b 22 61/)).toBeTruthy()
})
