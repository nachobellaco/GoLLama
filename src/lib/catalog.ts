import { EnabledTools } from '../types';

export interface ToolCatalogItem {
  key: keyof EnabledTools;
  label: string;
  description: string;
  estimatedTokens: number;
  group: 'memoria' | 'web';
}

export interface CommandCatalogItem {
  category: 'Herramientas y Web' | 'Memoria' | 'Perfiles y .env' | 'Sesión y modelo';
  syntax: string;
  description: string;
  example?: string;
  scope: 'Web y CLI' | 'Solo CLI';
  insertText?: string;
}

export const DEFAULT_ENABLED_TOOLS_CHARLA: EnabledTools = {
  guardar_error: true,
  buscar_errores: true,
  buscar_web: false,
  leer_pagina: false,
};

export const ALL_ENABLED_TOOLS: EnabledTools = {
  guardar_error: true,
  buscar_errores: true,
  buscar_web: true,
  leer_pagina: true,
};

export const TOOL_CATALOG: ToolCatalogItem[] = [
  {
    key: 'guardar_error',
    label: 'Guardar en memoria',
    description: 'Detecta errores con solución o notas y te pide confirmación antes de guardar.',
    estimatedTokens: 115,
    group: 'memoria',
  },
  {
    key: 'buscar_errores',
    label: 'Buscar en memoria',
    description: 'Consulta hechos y errores previos guardados antes de responder.',
    estimatedTokens: 65,
    group: 'memoria',
  },
  {
    key: 'buscar_web',
    label: 'Buscar en web',
    description: 'Busca datos actualizados en internet antes de responder.',
    estimatedTokens: 85,
    group: 'web',
  },
  {
    key: 'leer_pagina',
    label: 'Leer página web',
    description: 'Lee el contenido de una URL pública http/https que indiques en tu mensaje.',
    estimatedTokens: 65,
    group: 'web',
  },
];

export const MAX_TOOL_TOKENS = TOOL_CATALOG.reduce((sum, item) => sum + item.estimatedTokens, 0);

export function getToolTokenStats(tools: EnabledTools): {
  activeCount: number;
  totalCount: number;
  activeTokens: number;
  savedTokens: number;
} {
  let activeCount = 0;
  let activeTokens = 0;
  for (const item of TOOL_CATALOG) {
    if (tools[item.key]) {
      activeCount += 1;
      activeTokens += item.estimatedTokens;
    }
  }
  return {
    activeCount,
    totalCount: TOOL_CATALOG.length,
    activeTokens,
    savedTokens: Math.max(0, MAX_TOOL_TOKENS - activeTokens),
  };
}

export const COMMAND_CATALOG: CommandCatalogItem[] = [
  {
    category: 'Herramientas y Web',
    syntax: '/buscar <consulta>',
    description: 'Busca información actualizada en internet (sin API key en Go) y responde con las fuentes encontradas.',
    example: '/buscar precio actual del euro en dolares',
    scope: 'Web y CLI',
    insertText: '/buscar ',
  },
  {
    category: 'Herramientas y Web',
    syntax: '/web <url> [pregunta]',
    description: 'Descarga y lee una página pública http/https y responde exactamente lo que le pidas sobre ella.',
    example: '/web https://go.dev/doc/ que novedades trae',
    scope: 'Web y CLI',
    insertText: '/web ',
  },
  {
    category: 'Herramientas y Web',
    syntax: '/herramientas',
    description: 'Abre el menú interactivo para activar o desactivar cada herramienta y ahorrar tokens por turno.',
    example: '/herramientas off buscar_web',
    scope: 'Web y CLI',
    insertText: '/herramientas',
  },
  {
    category: 'Herramientas y Web',
    syntax: '/herramientas on|off <1-4|nombre|todas>',
    description: 'Enciende o apaga rápidamente una herramienta específica o todas a la vez.',
    example: '/herramientas off todas',
    scope: 'Solo CLI',
  },
  {
    category: 'Memoria',
    syntax: '/memoria',
    description: 'Muestra todos los hechos y errores guardados junto con su identificador (ID).',
    scope: 'Solo CLI',
  },
  {
    category: 'Memoria',
    syntax: '/guardar <nota>',
    description: 'Guarda un dato rápido en data/errors_memory.json pidiendo confirmación explícita [s/N].',
    example: '/guardar mi perro se llama pluto',
    scope: 'Solo CLI',
  },
  {
    category: 'Memoria',
    syntax: '/guardar',
    description: 'Abre el asistente paso a paso para registrar un error, su contexto y su solución verificada.',
    scope: 'Solo CLI',
  },
  {
    category: 'Memoria',
    syntax: '/olvidar <id>',
    description: 'Elimina una entrada concreta de la memoria usando el ID que muestra /memoria.',
    example: '/olvidar err-1798575046',
    scope: 'Solo CLI',
  },
  {
    category: 'Perfiles y .env',
    syntax: '/perfil [charla|programador|agente]',
    description: 'Consulta el perfil activo o cambia entre conversación ligera, código o agente con herramientas.',
    example: '/perfil programador',
    scope: 'Solo CLI',
  },
  {
    category: 'Perfiles y .env',
    syntax: '/recargar',
    description: 'Vuelve a leer el archivo .env al instante para probar cambios sin reiniciar GoLlama.',
    scope: 'Solo CLI',
  },
  {
    category: 'Perfiles y .env',
    syntax: '/restablecer',
    description: 'Restaura los ajustes iniciales de fábrica y vuelve automáticamente al perfil charla.',
    scope: 'Solo CLI',
  },
  {
    category: 'Sesión y modelo',
    syntax: '/modelos [on|off|embed on|embed off]',
    description: 'Muestra estado de los puertos (modelo 1, modelo 2 y nomic-embed-text) y activa/desactiva el modo multi-modelo.',
    example: '/modelos on',
    scope: 'Solo CLI',
  },
  {
    category: 'Sesión y modelo',
    syntax: '/sandbox <ruta|on|off>',
    description: 'Activa y delimita una carpeta segura para probar scripts con timeout y extensiones permitidas.',
    example: '/sandbox ./sandbox',
    scope: 'Solo CLI',
  },
  {
    category: 'Sesión y modelo',
    syntax: '/plan <objetivo>',
    description: 'Cambia a modo agente y organiza el trabajo en tareas guardadas en data/current_plan.json.',
    example: '/plan crear y probar script de respaldo',
    scope: 'Solo CLI',
  },
  {
    category: 'Sesión y modelo',
    syntax: '/ejecutar [script|--pasos N]',
    description: 'Inicia el bucle controlado con pausa (sleep), usa los modelos asignados y pide confirmación para guardar errores en memoria.',
    example: '/ejecutar',
    scope: 'Solo CLI',
  },
  {
    category: 'Sesión y modelo',
    syntax: '/archivo <ruta> [orden]',
    description: 'Lee un archivo local de texto (admite comillas y ~/) y ejecuta tu orden sobre su contenido (alias: /leer, /file, /resumir, /resume).',
    example: '/archivo ./guia.txt resumelo en 3 puntos',
    scope: 'Solo CLI',
  },
  {
    category: 'Sesión y modelo',
    syntax: '/pegar',
    description: 'Modo multilínea para pegar o escribir textos largos y enviarlos juntos con /fin.',
    scope: 'Solo CLI',
  },
  {
    category: 'Sesión y modelo',
    syntax: '/models',
    description: 'Lista los modelos disponibles cargados actualmente en tu llama-server.',
    scope: 'Solo CLI',
  },
  {
    category: 'Sesión y modelo',
    syntax: '/reset',
    description: 'Limpia el historial de la conversación actual manteniendo la memoria y el perfil.',
    scope: 'Solo CLI',
  },
  {
    category: 'Sesión y modelo',
    syntax: '/ayuda',
    description: 'Muestra esta guía de comandos (también funciona /help, /comandos o /?).',
    scope: 'Web y CLI',
    insertText: '/ayuda',
  },
  {
    category: 'Sesión y modelo',
    syntax: '/salir',
    description: 'Cierra la sesión interactiva de consola (alias: /exit, /quit).',
    scope: 'Solo CLI',
  },
];

export const COMMAND_CATEGORIES: CommandCatalogItem['category'][] = [
  'Herramientas y Web',
  'Memoria',
  'Perfiles y .env',
  'Sesión y modelo',
];
