import React from 'react'
import { createRoot } from 'react-dom/client'
import { TooltipProvider } from '@cyber/ui'
import ConfigPanel from '../../src/components/ConfigPanel'

createRoot(document.getElementById('root')!).render(<TooltipProvider>
  <ConfigPanel open status={null} onSaved={() => {}} onClose={() => {}} />
</TooltipProvider>)
