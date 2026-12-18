/**
 * 项目自有的线性图标集（24×24 视框，描边跟随 currentColor）。
 *
 * 原先全部来自 tdesign-icons-vue-next；改为 Naive UI 后不再依赖 TDesign 图标包。
 * 仅保留项目实际用到的图标，导出名与旧用法一致（`<UserIcon size="16px" class="..." />`），
 * 避免在各业务组件里批量改名；`size` 同时接受 px 字符串与数字（默认 1em，随字号缩放）。
 */
import { defineComponent, h, type PropType, type VNode } from 'vue'

type Child = VNode

function path(d: string, extra?: Record<string, unknown>): Child {
  return h('path', { d, ...extra })
}

function line(x1: number, y1: number, x2: number, y2: number): Child {
  return h('line', { x1, y1, x2, y2 })
}

function circle(cx: number, cy: number, r: number, extra?: Record<string, unknown>): Child {
  return h('circle', { cx, cy, r, ...extra })
}

function rect(x: number, y: number, width: number, height: number, rx?: number): Child {
  return h('rect', { x, y, width, height, rx })
}

function icon(name: string, children: () => Child[]) {
  return defineComponent({
    name,
    props: {
      size: { type: [String, Number] as PropType<string | number>, default: '1em' },
    },
    setup(props, { attrs }) {
      return () =>
        h(
          'svg',
          {
            xmlns: 'http://www.w3.org/2000/svg',
            viewBox: '0 0 24 24',
            width: props.size,
            height: props.size,
            fill: 'none',
            stroke: 'currentColor',
            'stroke-width': 1.8,
            'stroke-linecap': 'round',
            'stroke-linejoin': 'round',
            'aria-hidden': 'true',
            focusable: 'false',
            ...attrs,
          },
          children(),
        )
    },
  })
}

const PHONE_PATH =
  'M22 16.92v3a2 2 0 0 1-2.18 2 19.79 19.79 0 0 1-8.63-3.07 19.5 19.5 0 0 1-6-6 19.79 19.79 0 0 1-3.07-8.67A2 2 0 0 1 4.11 2h3a2 2 0 0 1 2 1.72c.127.96.361 1.903.7 2.81a2 2 0 0 1-.45 2.11L8.09 9.91a16 16 0 0 0 6 6l1.27-1.27a2 2 0 0 1 2.11-.45c.907.339 1.85.573 2.81.7A2 2 0 0 1 22 16.92z'
const VIDEO_PATH = ['M16 10l6-3v10l-6-3z', 'M14 7H4a2 2 0 0 0-2 2v6a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V9a2 2 0 0 0-2-2z']

export const AddIcon = icon('AddIcon', () => [path('M12 5v14'), path('M5 12h14')])

export const ArrowLeftIcon = icon('ArrowLeftIcon', () => [path('M19 12H5'), path('M12 19l-7-7 7-7')])

export const CallIcon = icon('CallIcon', () => [path(PHONE_PATH)])

export const CallOffIcon = icon('CallOffIcon', () => [
  path(PHONE_PATH),
  path('M2 2l20 20'),
])

export const CameraIcon = icon('CameraIcon', () => VIDEO_PATH.map((d) => path(d)))

export const CameraOffIcon = icon('CameraOffIcon', () => [
  ...VIDEO_PATH.map((d) => path(d)),
  path('M2 2l20 20'),
])

export const ChatIcon = icon('ChatIcon', () => [
  path('M21 11.5a8.38 8.38 0 0 1-.9 3.8 8.5 8.5 0 0 1-7.6 4.7 8.38 8.38 0 0 1-3.8-.9L3 21l1.9-5.7a8.38 8.38 0 0 1-.9-3.8 8.5 8.5 0 0 1 4.7-7.6 8.38 8.38 0 0 1 3.8-.9h.5a8.48 8.48 0 0 1 8 8v.5z'),
])

export const CheckIcon = icon('CheckIcon', () => [path('M20 6L9 17l-5-5')])

export const ChevronRightIcon = icon('ChevronRightIcon', () => [path('M9 18l6-6-6-6')])

export const CloseIcon = icon('CloseIcon', () => [path('M18 6L6 18'), path('M6 6l12 12')])

export const CopyIcon = icon('CopyIcon', () => [
  rect(9, 9, 13, 13, 2),
  path('M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1'),
])

export const DashboardIcon = icon('DashboardIcon', () => [
  rect(3, 3, 7, 7, 1),
  rect(14, 3, 7, 7, 1),
  rect(14, 14, 7, 7, 1),
  rect(3, 14, 7, 7, 1),
])

export const DataIcon = icon('DataIcon', () => [
  h('ellipse', { cx: 12, cy: 5, rx: 9, ry: 3 }),
  path('M3 5v14a9 3 0 0 0 18 0V5'),
  path('M3 12a9 3 0 0 0 18 0'),
])

export const DesktopIcon = icon('DesktopIcon', () => [
  rect(2, 3, 20, 14, 2),
  line(8, 21, 16, 21),
  line(12, 17, 12, 21),
])

export const EditIcon = icon('EditIcon', () => [
  path('M12 20h9'),
  path('M16.5 3.5a2.121 2.121 0 0 1 3 3L7 19l-4 1 1-4Z'),
])

export const ExtensionIcon = icon('ExtensionIcon', () => [
  path('M9 2v6'),
  path('M15 2v6'),
  path('M6 8h12v3a6 6 0 0 1-12 0V8z'),
  path('M12 17v5'),
])

export const InfoCircleIcon = icon('InfoCircleIcon', () => [
  circle(12, 12, 10),
  path('M12 16v-4'),
  path('M12 8h.01'),
])

export const KeyIcon = icon('KeyIcon', () => [
  circle(7.5, 15.5, 5.5),
  path('M11.5 11.5L21 2'),
  path('M16 7l3 3'),
])

export const LaptopIcon = icon('LaptopIcon', () => [
  rect(3, 5, 18, 11, 2),
  path('M2 20h20'),
])

export const LockOnIcon = icon('LockOnIcon', () => [
  rect(3, 11, 18, 10, 2),
  path('M7 11V7a5 5 0 0 1 10 0v4'),
])

export const MailIcon = icon('MailIcon', () => [
  rect(2, 4, 20, 16, 2),
  path('M22 6l-10 7L2 6'),
])

export const MicrophoneIcon = icon('MicrophoneIcon', () => [
  rect(9, 2, 6, 12, 3),
  path('M5 10v2a7 7 0 0 0 14 0v-2'),
  line(12, 19, 12, 22),
  line(8, 22, 16, 22),
])

export const MobileIcon = icon('MobileIcon', () => [
  rect(6, 2, 12, 20, 2),
  line(12, 18, 12, 18.01),
])

export const MoonIcon = icon('MoonIcon', () => [
  path('M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z'),
])

export const NotificationIcon = icon('NotificationIcon', () => [
  path('M18 8A6 6 0 0 0 6 8c0 7-3 9-3 9h18s-3-2-3-9'),
  path('M13.73 21a2 2 0 0 1-3.46 0'),
])

export const PaletteIcon = icon('PaletteIcon', () => [
  path('M12 2a10 10 0 0 0 0 20c1.1 0 2-.9 2-2 0-.5-.2-1-.5-1.3-.3-.4-.5-.8-.5-1.2 0-1.1.9-2 2-2h2.5A4.5 4.5 0 0 0 22 11a10 10 0 0 0-10-9z'),
  circle(7.5, 11.5, 1),
  circle(10.5, 7.5, 1),
  circle(15, 7.5, 1),
])

export const RefreshIcon = icon('RefreshIcon', () => [
  path('M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16'),
  path('M3 21v-5h5'),
  path('M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8'),
  path('M21 3v5h-5'),
])

export const SearchIcon = icon('SearchIcon', () => [
  circle(11, 11, 7),
  line(21, 21, 16.65, 16.65),
])

export const ServerIcon = icon('ServerIcon', () => [
  rect(2, 3, 20, 7, 2),
  rect(2, 14, 20, 7, 2),
  line(6, 6.5, 6.01, 6.5),
  line(6, 17.5, 6.01, 17.5),
])

export const SettingIcon = icon('SettingIcon', () => [
  circle(12, 12, 3),
  path(
    'M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z',
  ),
])

export const SoundMuteIcon = icon('SoundMuteIcon', () => [
  path('M11 5L6 9H2v6h4l5 4V5z'),
  line(23, 9, 17, 15),
  line(17, 9, 23, 15),
])

export const StarIcon = icon('StarIcon', () => [
  path('M12 2l3.09 6.26L22 9.27l-5 4.87 1.18 6.88L12 17.77l-6.18 3.25L7 14.14 2 9.27l6.91-1.01L12 2z'),
])

export const SunnyIcon = icon('SunnyIcon', () => [
  circle(12, 12, 4),
  path('M12 2v2'),
  path('M12 20v2'),
  path('M4.93 4.93l1.41 1.41'),
  path('M17.66 17.66l1.41 1.41'),
  path('M2 12h2'),
  path('M20 12h2'),
  path('M6.34 17.66l-1.41 1.41'),
  path('M19.07 4.93l-1.41 1.41'),
])

export const TabletIcon = icon('TabletIcon', () => [
  rect(4, 2, 16, 20, 2),
  line(12, 18, 12, 18.01),
])

export const TranslateIcon = icon('TranslateIcon', () => [
  circle(12, 12, 10),
  path('M2 12h20'),
  path('M12 2a15.3 15.3 0 0 1 4 10 15.3 15.3 0 0 1-4 10 15.3 15.3 0 0 1-4-10 15.3 15.3 0 0 1 4-10z'),
])

export const UserCircleIcon = icon('UserCircleIcon', () => [
  circle(12, 12, 10),
  circle(12, 10, 3.2),
  path('M6.5 19.2a6.5 6.5 0 0 1 11 0'),
])

export const UserIcon = icon('UserIcon', () => [
  circle(12, 8, 4),
  path('M4 21a8 8 0 0 1 16 0'),
])

export const UsergroupIcon = icon('UsergroupIcon', () => [
  circle(9, 8, 3.5),
  path('M2.5 20a6.5 6.5 0 0 1 13 0'),
  path('M16 4.5a3.5 3.5 0 0 1 0 7'),
  path('M18 14.2a6.5 6.5 0 0 1 3.5 5.8'),
])
