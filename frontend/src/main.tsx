import { createRoot } from 'react-dom/client'
import { DownloadPage } from './DownloadPage'
import { UploadPage } from './UploadPage'
import './style.css'

// Two pages do not need a router: the share link is the only other path.
const id = location.pathname.match(/^\/d\/([^/]+)$/)?.[1]

createRoot(document.getElementById('root')!).render(id ? <DownloadPage id={id} /> : <UploadPage />)
