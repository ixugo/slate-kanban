export const maxFiles = 6
export const maxFileBytes = 64 * 1024 * 1024

export function isPicture(file: File) {
  return (file.type.startsWith('image/') && file.type !== 'image/svg+xml') ||
    /\.(png|jpe?g|gif|webp|avif|bmp|heic|tiff?)$/i.test(file.name)
}

// Preserve the original bytes and extension. The selected CLI owns image processing.
export function attachmentBody(turn: object, files: File[]) {
  const form = new FormData()
  form.append('turn', JSON.stringify(turn))
  for (const file of files) {
    form.append(isPicture(file) ? 'picture' : 'file', file)
  }
  return form
}
