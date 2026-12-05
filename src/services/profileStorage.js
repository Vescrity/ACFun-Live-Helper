let storageScope = "preview"

export function setStorageProfile(name, mini) {
  if (typeof name === "string" && name) {
    storageScope = `profile.${name}.${mini ? "mini" : "main"}`
  }
}

export function profileStorageKey(key) {
  return `aclivehelper.v2.${storageScope}.${key}`
}
