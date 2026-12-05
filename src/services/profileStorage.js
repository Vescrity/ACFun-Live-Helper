let storageScope = "preview"

export function setStorageProfile(name) {
  if (typeof name === "string" && name) {
    storageScope = `profile.${name}`
  }
}

export function profileStorageKey(key) {
  return `aclivehelper.v2.${storageScope}.${key}`
}
