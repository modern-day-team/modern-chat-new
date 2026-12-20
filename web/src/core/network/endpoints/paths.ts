/**
 * REST 路径拼接的唯一入口。
 *
 * 用例层里大量「按 id 定位」的路径，原先各自写 `` `/x/${encodeURIComponent(String(id))}` ``：
 * 既啰嗦、又容易出现漏编码（id 里带 `/`、`?` 时会拼出错误的路径）。
 * 这里集中成一个函数，调用方写成 `'/agents' + seg(id)` 即可。
 */
export const seg = (value: string | number): string => '/' + encodeURIComponent(String(value))