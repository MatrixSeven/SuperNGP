import ReactDOM from 'react-dom/client'
import { ConfigProvider } from '@arco-design/web-react'
import zhCN from '@arco-design/web-react/es/locale/zh-CN'
import '@arco-design/web-react/es/Table/style/css.js'
import "@arco-design/web-react/es/Skeleton/style/css.js"
import '@arco-design/web-react/es/Drawer/style/css.js'
import '@arco-design/web-react/es/Modal/style/css.js'
import '@arco-design/web-react/es/Message/style/css.js'
import '@arco-design/web-react/es/Alert/style/css.js'
import '@arco-design/web-react/es/Switch/style/css.js'
import '@arco-design/web-react/es/Dropdown/style/css.js'
import '@arco-design/web-react/es/Popconfirm/style/css.js'
import App from './App'
import './style.css'
import './operations.css'

ReactDOM.createRoot(document.getElementById('root')!).render(
  <ConfigProvider locale={zhCN} componentConfig={{ Button: { size: 'small' } }}>
    <App />
  </ConfigProvider>,
)
